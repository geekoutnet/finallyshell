//! A small C API over IronRDP, for Finallyshell to load with purego.
//!
//! A connection takes two steps, so that the app checks the server's
//! certificate before any credentials leave: `frdp_connect` opens the TCP
//! connection and the TLS session and returns the certificate's SHA-256;
//! `frdp_login` then runs CredSSP (NLA) and the rest of the connection
//! sequence. After it, one thread calls `frdp_poll` in a loop, which reads
//! and decodes what the server sends and sends the input that the other
//! `frdp_*` input functions queued from any thread.
//!
//! No function calls back into the app, and none panics across the
//! boundary: errors are return values, with their text from `frdp_error`.

use std::ffi::{CStr, c_char};
use std::io;
use std::net::{TcpStream, ToSocketAddrs};
use std::panic::{AssertUnwindSafe, catch_unwind};
use std::sync::Mutex;
use std::time::Duration;

use ironrdp_blocking::Framed;
use ironrdp_connector::sspi::network_client::NetworkClient;
use ironrdp_connector::{ClientConnector, ConnectionResult};
use ironrdp_graphics::image_processing::PixelFormat;
use ironrdp_input::{Database, MouseButton, MousePosition, Operation, Scancode, WheelRotations};
use ironrdp_pdu::geometry::{InclusiveRectangle, Rectangle as _};
use ironrdp_session::image::DecodedImage;
use ironrdp_session::{ActiveStage, ActiveStageBuilder, ActiveStageOutput};
use serde::Deserialize;
use sha2::{Digest, Sha256};

mod config;
mod tls;

type TlsStream = rustls::StreamOwned<rustls::ClientConnection, TcpStream>;

/// What `frdp_connect` reads, as JSON.
#[derive(Deserialize)]
struct ConnectOptions {
    host: String,
    #[serde(default = "default_port")]
    port: u16,
    #[serde(default)]
    user: String,
    #[serde(default)]
    password: String,
    #[serde(default)]
    domain: String,
    #[serde(default = "default_width")]
    width: u16,
    #[serde(default = "default_height")]
    height: u16,
    #[serde(default)]
    client_name: String,
    /// Seconds to wait for the server while connecting.
    #[serde(default = "default_timeout")]
    timeout: u64,
}

fn default_port() -> u16 {
    3389
}
fn default_width() -> u16 {
    1280
}
fn default_height() -> u16 {
    800
}
fn default_timeout() -> u64 {
    15
}

enum State {
    /// Between frdp_connect and frdp_login.
    Secured {
        connector: Box<ClientConnector>,
        framed: Framed<TlsStream>,
        upgraded: ironrdp_blocking::Upgraded,
        public_key: Vec<u8>,
        server_name: String,
    },
    Active {
        framed: Framed<TlsStream>,
        stage: Box<ActiveStage>,
        image: DecodedImage,
        input: Database,
    },
    Closed,
}

pub struct Session {
    state: Mutex<State>,
    /// Input queued by any thread for frdp_poll to send.
    queue: Mutex<Vec<Operation>>,
    /// The region of the image changed since frdp_copy last copied it.
    dirty: Mutex<Option<InclusiveRectangle>>,
    error: Mutex<String>,
    cert_sha256: [u8; 32],
    /// The desktop's size, once logged in.
    size: Mutex<(u16, u16)>,
}

/// Results of frdp_poll, as bits.
pub const FRDP_UPDATED: i32 = 1;
pub const FRDP_ENDED: i32 = 2;
pub const FRDP_RESIZED: i32 = 4;

fn guard<T>(fail: T, f: impl FnOnce() -> T) -> T {
    catch_unwind(AssertUnwindSafe(f)).unwrap_or(fail)
}

fn set_error(s: &Session, msg: impl Into<String>) {
    *s.error.lock().unwrap() = msg.into();
}

/// Writes msg, NUL-terminated and cut to fit, into buf.
unsafe fn write_cstr(msg: &str, buf: *mut c_char, len: usize) {
    if buf.is_null() || len == 0 {
        return;
    }
    let n = msg.len().min(len - 1);
    unsafe {
        std::ptr::copy_nonoverlapping(msg.as_ptr(), buf.cast::<u8>(), n);
        *buf.add(n) = 0;
    }
}

/// The library's version, a static NUL-terminated string.
#[unsafe(no_mangle)]
pub extern "C" fn frdp_version() -> *const c_char {
    c"finallyrdp 0.1.0".as_ptr()
}

/// Opens the connection that options (JSON, see ConnectOptions) describe,
/// as far as the TLS session: the certificate's SHA-256 is then
/// frdp_cert_sha256's. Returns null on failure, with the reason in err.
///
/// # Safety
/// options is a NUL-terminated string; err has room for errlen bytes.
#[unsafe(no_mangle)]
pub unsafe extern "C" fn frdp_connect(options: *const c_char, err: *mut c_char, errlen: usize) -> *mut Session {
    guard(std::ptr::null_mut(), || {
        let opts = unsafe { CStr::from_ptr(options) }.to_string_lossy().into_owned();
        match connect(&opts) {
            Ok(s) => Box::into_raw(Box::new(s)),
            Err(e) => {
                unsafe { write_cstr(&e, err, errlen) };
                std::ptr::null_mut()
            }
        }
    })
}

fn connect(opts: &str) -> Result<Session, String> {
    let o: ConnectOptions = serde_json::from_str(opts).map_err(|e| format!("options: {e}"))?;
    let timeout = Duration::from_secs(o.timeout.max(1));
    let addr = (o.host.as_str(), o.port)
        .to_socket_addrs()
        .map_err(|e| format!("resolve {}: {e}", o.host))?
        .next()
        .ok_or_else(|| format!("resolve {}: no address", o.host))?;
    let tcp = TcpStream::connect_timeout(&addr, timeout).map_err(|e| format!("connect {addr}: {e}"))?;
    tcp.set_read_timeout(Some(timeout)).map_err(|e| e.to_string())?;
    tcp.set_nodelay(true).ok();
    let client_addr = tcp.local_addr().map_err(|e| e.to_string())?;

    let cfg = config::build(&o);
    let mut connector = ClientConnector::new(cfg, client_addr);
    let mut framed = Framed::new(tcp);
    let should_upgrade = ironrdp_blocking::connect_begin(&mut framed, &mut connector).map_err(|e| format!("negotiate: {e}"))?;
    let tcp = framed.into_inner_no_leftover();
    let (stream, cert) = tls::upgrade(tcp, &o.host).map_err(|e| format!("TLS: {e}"))?;
    let public_key = tls::public_key(&cert).map_err(|e| format!("certificate: {e}"))?;
    let upgraded = ironrdp_blocking::mark_as_upgraded(should_upgrade, &mut connector);

    Ok(Session {
        state: Mutex::new(State::Secured {
            connector: Box::new(connector),
            framed: Framed::new(stream),
            upgraded,
            public_key,
            server_name: o.host.clone(),
        }),
        queue: Mutex::new(Vec::new()),
        dirty: Mutex::new(None),
        error: Mutex::new(String::new()),
        cert_sha256: Sha256::digest(&cert).into(),
        size: Mutex::new((0, 0)),
    })
}

/// Copies the SHA-256 of the server's certificate (32 bytes) into out.
///
/// # Safety
/// s is from frdp_connect; out has room for 32 bytes.
#[unsafe(no_mangle)]
pub unsafe extern "C" fn frdp_cert_sha256(s: *const Session, out: *mut u8) {
    guard((), || unsafe { std::ptr::copy_nonoverlapping((*s).cert_sha256.as_ptr(), out, 32) })
}

/// No Kerberos: logging in uses NTLM, which needs no network of its own.
struct NoNetwork;

impl NetworkClient for NoNetwork {
    fn send(&self, _: &ironrdp_connector::sspi::generator::NetworkRequest) -> ironrdp_connector::sspi::Result<Vec<u8>> {
        Err(ironrdp_connector::sspi::Error::new(
            ironrdp_connector::sspi::ErrorKind::NoAuthenticatingAuthority,
            "Kerberos is not supported",
        ))
    }
}

/// Logs in and finishes the connection sequence. Returns 0, or -1 with
/// the reason in frdp_error.
///
/// # Safety
/// s is from frdp_connect.
#[unsafe(no_mangle)]
pub unsafe extern "C" fn frdp_login(s: *mut Session) -> i32 {
    let s = unsafe { &*s };
    guard(-1, || match login(s) {
        Ok(()) => 0,
        Err(e) => {
            set_error(s, e);
            -1
        }
    })
}

fn login(s: &Session) -> Result<(), String> {
    let mut st = s.state.lock().unwrap();
    let State::Secured { connector, mut framed, upgraded, public_key, server_name } = std::mem::replace(&mut *st, State::Closed)
    else {
        return Err("not connected".into());
    };
    let result: ConnectionResult = ironrdp_blocking::connect_finalize(
        upgraded,
        *connector,
        &mut framed,
        &mut NoNetwork,
        server_name.into(),
        public_key,
        None,
    )
    .and_then(ironrdp_connector::ConnectionOutcome::into_connected)
    .map_err(|e| format!("login: {e}"))?;

    let (w, h) = (result.desktop_size.width, result.desktop_size.height);
    *s.size.lock().unwrap() = (w, h);
    let image = DecodedImage::new(PixelFormat::RgbA32, w, h);
    let stage = ActiveStageBuilder {
        static_channels: result.static_channels,
        user_channel_id: result.user_channel_id,
        io_channel_id: result.io_channel_id,
        message_channel_id: result.message_channel_id,
        share_id: result.share_id,
        compression_type: result.compression_type,
        enable_server_pointer: result.enable_server_pointer,
        pointer_software_rendering: result.pointer_software_rendering,
    }
    .build();
    *st = State::Active { framed, stage: Box::new(stage), image, input: Database::new() };
    Ok(())
}

/// Reads and handles what the server sends for up to timeout_ms, and sends
/// the queued input. Returns FRDP_* bits, or -1 with the reason in
/// frdp_error.
///
/// # Safety
/// s is from frdp_connect, logged in; one thread polls at a time.
#[unsafe(no_mangle)]
pub unsafe extern "C" fn frdp_poll(s: *mut Session, timeout_ms: u32) -> i32 {
    let s = unsafe { &*s };
    guard(-1, || match poll(s, timeout_ms) {
        Ok(bits) => bits,
        Err(e) => {
            set_error(s, e);
            -1
        }
    })
}

fn poll(s: &Session, timeout_ms: u32) -> Result<i32, String> {
    let mut st = s.state.lock().unwrap();
    let State::Active { framed, stage, image, input } = &mut *st else {
        return Err("not logged in".into());
    };
    let mut bits = 0;

    let ops = std::mem::take(&mut *s.queue.lock().unwrap());
    if !ops.is_empty() {
        let events = input.apply(ops);
        let outs = stage.process_fastpath_input(image, &events).map_err(|e| format!("input: {e}"))?;
        bits |= handle(s, framed, outs)?;
    }

    let timeout = Duration::from_millis(u64::from(timeout_ms.max(1)));
    framed.get_inner_mut().0.sock.set_read_timeout(Some(timeout)).map_err(|e| e.to_string())?;
    // Read what has come, without waiting again after the first frame.
    loop {
        match framed.read_pdu() {
            Ok((action, payload)) => {
                let outs = stage
                    .process(image, action, &payload, framed.last_read_at())
                    .map_err(|e| format!("session: {e}"))?;
                bits |= handle(s, framed, outs)?;
                if bits & FRDP_ENDED != 0 {
                    break;
                }
                framed.get_inner_mut().0.sock.set_read_timeout(Some(Duration::from_millis(1))).ok();
            }
            Err(e) if matches!(e.kind(), io::ErrorKind::WouldBlock | io::ErrorKind::TimedOut) => break,
            Err(e) if e.kind() == io::ErrorKind::UnexpectedEof => {
                bits |= FRDP_ENDED;
                break;
            }
            Err(e) => return Err(format!("read: {e}")),
        }
    }
    if bits & FRDP_ENDED != 0 {
        *st = State::Closed;
    }
    Ok(bits)
}

fn handle(s: &Session, framed: &mut Framed<TlsStream>, outs: Vec<ActiveStageOutput>) -> Result<i32, String> {
    let mut bits = 0;
    for out in outs {
        match out {
            ActiveStageOutput::ResponseFrame(frame) => framed.write_all(&frame).map_err(|e| format!("write: {e}"))?,
            ActiveStageOutput::GraphicsUpdate(r) => {
                let mut d = s.dirty.lock().unwrap();
                *d = Some(match d.take() {
                    Some(old) => old.union(&r),
                    None => r,
                });
                bits |= FRDP_UPDATED;
            }
            ActiveStageOutput::Terminate(_) => bits |= FRDP_ENDED,
            ActiveStageOutput::DeactivateAll => {
                // Reactivation (the server changing the desktop's size) comes
                // with resizing, in a later version.
                bits |= FRDP_RESIZED;
            }
            _ => {}
        }
    }
    Ok(bits)
}

/// The desktop's size in pixels.
///
/// # Safety
/// s is from frdp_connect; w and h are valid.
#[unsafe(no_mangle)]
pub unsafe extern "C" fn frdp_size(s: *const Session, w: *mut u32, h: *mut u32) {
    guard((), || {
        let (sw, sh) = *unsafe { &*s }.size.lock().unwrap();
        unsafe {
            *w = u32::from(sw);
            *h = u32::from(sh);
        }
    })
}

/// Copies the pixels that changed since the last call into dst, an RGBA
/// image of the desktop's size with stride bytes a row, and reports the
/// rectangle copied (x, y, width, height in out[0..4]). Returns 1 when
/// something changed, else 0.
///
/// # Safety
/// s is from frdp_connect; dst holds stride*height bytes; out holds 4.
#[unsafe(no_mangle)]
pub unsafe extern "C" fn frdp_copy(s: *mut Session, dst: *mut u8, stride: usize, out: *mut u32) -> i32 {
    let s = unsafe { &*s };
    guard(0, || {
        let Some(r) = s.dirty.lock().unwrap().take() else { return 0 };
        let st = s.state.lock().unwrap();
        let State::Active { image, .. } = &*st else { return 0 };
        let (iw, ih) = (usize::from(image.width()), usize::from(image.height()));
        let x0 = usize::from(r.left).min(iw);
        let y0 = usize::from(r.top).min(ih);
        let x1 = (usize::from(r.right) + 1).min(iw);
        let y1 = (usize::from(r.bottom) + 1).min(ih);
        if x1 <= x0 || y1 <= y0 {
            return 0;
        }
        let src = image.data();
        let src_stride = iw * 4;
        for y in y0..y1 {
            let from = &src[y * src_stride + x0 * 4..y * src_stride + x1 * 4];
            unsafe { std::ptr::copy_nonoverlapping(from.as_ptr(), dst.add(y * stride + x0 * 4), from.len()) };
        }
        unsafe {
            for (i, v) in [x0, y0, x1 - x0, y1 - y0].into_iter().enumerate() {
                *out.add(i) = v as u32;
            }
        }
        1
    })
}

fn queue(s: *mut Session, ops: impl IntoIterator<Item = Operation>) {
    let s = unsafe { &*s };
    guard((), || s.queue.lock().unwrap().extend(ops))
}

/// Queues a key, by its PC/AT set 1 scancode (0xE0xx for extended keys).
///
/// # Safety
/// s is from frdp_connect.
#[unsafe(no_mangle)]
pub unsafe extern "C" fn frdp_key(s: *mut Session, scancode: u16, down: i32) {
    let sc = Scancode::from_u16(scancode);
    queue(s, [if down != 0 { Operation::KeyPressed(sc) } else { Operation::KeyReleased(sc) }]);
}

/// Queues a character typed, for keys that have no scancode here.
///
/// # Safety
/// s is from frdp_connect.
#[unsafe(no_mangle)]
pub unsafe extern "C" fn frdp_unicode(s: *mut Session, ch: u32, down: i32) {
    if let Some(c) = char::from_u32(ch) {
        queue(s, [if down != 0 { Operation::UnicodeKeyPressed(c) } else { Operation::UnicodeKeyReleased(c) }]);
    }
}

/// Queues the pointer moving to (x, y), in desktop pixels.
///
/// # Safety
/// s is from frdp_connect.
#[unsafe(no_mangle)]
pub unsafe extern "C" fn frdp_mouse_move(s: *mut Session, x: u16, y: u16) {
    queue(s, [Operation::MouseMove(MousePosition { x, y })]);
}

/// Queues a mouse button: 0 left, 1 middle, 2 right, 3 and 4 the side
/// buttons.
///
/// # Safety
/// s is from frdp_connect.
#[unsafe(no_mangle)]
pub unsafe extern "C" fn frdp_mouse_button(s: *mut Session, button: u32, down: i32) {
    let b = match button {
        0 => MouseButton::Left,
        1 => MouseButton::Middle,
        2 => MouseButton::Right,
        3 => MouseButton::X1,
        4 => MouseButton::X2,
        _ => return,
    };
    queue(s, [if down != 0 { Operation::MouseButtonPressed(b) } else { Operation::MouseButtonReleased(b) }]);
}

/// Queues wheel rotation, in units of 1/120 of a notch; vertical 0 is the
/// horizontal wheel.
///
/// # Safety
/// s is from frdp_connect.
#[unsafe(no_mangle)]
pub unsafe extern "C" fn frdp_wheel(s: *mut Session, vertical: i32, units: i16) {
    queue(s, [Operation::WheelRotations(WheelRotations { is_vertical: vertical != 0, rotation_units: units })]);
}

/// Copies the last error into buf, NUL-terminated.
///
/// # Safety
/// s is from frdp_connect; buf has room for len bytes.
#[unsafe(no_mangle)]
pub unsafe extern "C" fn frdp_error(s: *const Session, buf: *mut c_char, len: usize) {
    guard((), || {
        let msg = unsafe { &*s }.error.lock().unwrap().clone();
        unsafe { write_cstr(&msg, buf, len) }
    })
}

/// Closes the connection and frees s. Call it once, when no frdp_poll is
/// running.
///
/// # Safety
/// s is from frdp_connect.
#[unsafe(no_mangle)]
pub unsafe extern "C" fn frdp_close(s: *mut Session) {
    if s.is_null() {
        return;
    }
    guard((), || {
        let s = unsafe { Box::from_raw(s) };
        if let State::Active { framed, stage, .. } = &mut *s.state.lock().unwrap() {
            if let Ok(outs) = stage.graceful_shutdown() {
                for out in outs {
                    if let ActiveStageOutput::ResponseFrame(f) = out {
                        let _ = framed.write_all(&f);
                    }
                }
            }
            let _ = framed.get_inner_mut().0.sock.shutdown(std::net::Shutdown::Both);
        }
    })
}
