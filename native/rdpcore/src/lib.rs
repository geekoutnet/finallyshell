//! A small C API over IronRDP, for Finallyshell to load with purego.
//!
//! A connection takes two steps, so that the app checks the server's
//! certificate before any credentials leave: `frdp_connect` opens the TCP
//! connection and the TLS session and returns the certificate's SHA-256;
//! `frdp_login` then runs CredSSP (NLA) and the rest of the connection
//! sequence. After it, one thread calls `frdp_poll` in a loop, which reads
//! and decodes what the server sends and sends what the other functions
//! queued from any thread: input, a new size, clipboard text.
//!
//! No function calls back into the app, and none panics across the
//! boundary: errors are return values, with their text from `frdp_error`.

use std::ffi::{CStr, c_char};
use std::io;
use std::net::{TcpStream, ToSocketAddrs};
use std::panic::{AssertUnwindSafe, catch_unwind};
use std::sync::{Arc, Mutex};
use std::time::Duration;

use ironrdp_blocking::Framed;
use ironrdp_cliprdr::CliprdrClient;
use ironrdp_connector::connection_activation::{ConnectionActivationFactory, ConnectionActivationState};
use ironrdp_connector::sspi::network_client::NetworkClient;
use ironrdp_connector::{ClientConnector, ConnectionResult, Sequence as _};
use ironrdp_core::WriteBuf;
use ironrdp_displaycontrol::client::DisplayControlClient;
use ironrdp_dvc::DrdynvcClient;
use ironrdp_graphics::image_processing::PixelFormat;
use ironrdp_input::{Database, MouseButton, MousePosition, Operation, Scancode, WheelRotations};
use ironrdp_pdu::geometry::{InclusiveRectangle, Rectangle as _};
use ironrdp_session::image::DecodedImage;
use ironrdp_session::{ActiveStage, ActiveStageBuilder, ActiveStageOutput, GracefulDisconnectReason};
use serde::Deserialize;
use sha2::{Digest, Sha256};

mod clip;
mod config;
mod gfx;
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
    /// Share text on the clipboard.
    #[serde(default)]
    clipboard: bool,
    /// Log in with CredSSP (NLA), as servers mostly require; false for
    /// TLS alone, where the server shows its own login screen.
    #[serde(default = "default_true")]
    nla: bool,
    /// A program to start instead of the desktop, in program_folder.
    #[serde(default)]
    program: String,
    #[serde(default)]
    program_folder: String,
    /// The graphics pipeline (gfx.rs): modern codecs and, with a decoder,
    /// H.264.
    #[serde(default = "default_true")]
    graphics: bool,
    /// Cisco's OpenH264 library, for H.264 where Windows' decoder is not.
    #[serde(default)]
    openh264: String,
}

fn default_true() -> bool {
    true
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
        activation: ConnectionActivationFactory,
    },
    Closed,
}

/// What the app queues for frdp_poll to send.
enum Input {
    Op(Operation),
    ReleaseAll,
    Sync { scroll: bool, num: bool, caps: bool },
}

pub struct Session {
    state: Mutex<State>,
    queue: Mutex<Vec<Input>>,
    /// The size the app asked for, sent at the next poll.
    resize: Mutex<Option<(u32, u32)>>,
    /// The region of the image changed since frdp_copy last copied it.
    dirty: Mutex<Option<InclusiveRectangle>>,
    error: Mutex<String>,
    cert_sha256: [u8; 32],
    /// The desktop's size, once logged in.
    size: Mutex<(u16, u16)>,
    clip: clip::Shared,
    timeout: Duration,
    /// The highest graphics mode that actually decoded pixels.
    graphics: Arc<std::sync::atomic::AtomicI32>,
}

/// Results of frdp_poll, as bits.
pub const FRDP_UPDATED: i32 = 1;
pub const FRDP_ENDED: i32 = 2;
pub const FRDP_RESIZED: i32 = 4;
pub const FRDP_CLIPBOARD: i32 = 8;

/// What frdp_graphics returns: bitmap updates of the core protocol, the
/// graphics pipeline without H.264, with H.264 (AVC420), and with H.264
/// in full color (AVC444).
pub const FRDP_BITMAPS: i32 = 0;
pub const FRDP_GFX: i32 = 1;
pub const FRDP_GFX_AVC420: i32 = 2;
pub const FRDP_GFX_AVC444: i32 = 3;

fn guard<T>(fail: T, f: impl FnOnce() -> T) -> T {
    catch_unwind(AssertUnwindSafe(f)).unwrap_or(fail)
}

fn set_error(s: &Session, msg: impl Into<String>) {
    if let Ok(mut e) = s.error.lock() {
        *e = msg.into();
    }
}

/// Writes msg, NUL-terminated and cut to fit, into buf.
unsafe fn write_cstr(msg: &str, buf: *mut c_char, len: usize) {
    if buf.is_null() || len == 0 {
        return;
    }
    let mut n = msg.len().min(len - 1);
    while !msg.is_char_boundary(n) {
        n -= 1;
    }
    unsafe {
        std::ptr::copy_nonoverlapping(msg.as_ptr(), buf.cast::<u8>(), n);
        *buf.add(n) = 0;
    }
}

/// The library's version, a static NUL-terminated string.
#[unsafe(no_mangle)]
pub extern "C" fn frdp_version() -> *const c_char {
    c"finallyrdp 0.3.0".as_ptr()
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

/// Logs IronRDP's tracing to stderr when $FINALLYRDP_LOG sets a filter, as
/// "info" or "ironrdp_cliprdr=trace", for finding what a server does.
fn init_log() {
    static ONCE: std::sync::Once = std::sync::Once::new();
    ONCE.call_once(|| {
        if let Ok(filter) = std::env::var("FINALLYRDP_LOG") {
            let _ = tracing_subscriber::fmt()
                .with_env_filter(tracing_subscriber::EnvFilter::new(filter))
                .with_writer(std::io::stderr)
                .try_init();
        }
    });
}

fn connect(opts: &str) -> Result<Session, String> {
    init_log();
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

    let clip: clip::Shared = Arc::new(Mutex::new(clip::Clip::default()));
    let mut dvc = DrdynvcClient::new().with_dynamic_channel_factory(ironrdp_displaycontrol::CHANNEL_NAME, || {
        DisplayControlClient::new(|_| Ok(Vec::new()))
    });
    let graphics = Arc::new(std::sync::atomic::AtomicI32::new(FRDP_BITMAPS));
    if o.graphics {
        // xrdp closes and reopens EGFX when the desktop changes size.
        dvc = dvc.with_dynamic_channel_factory(
            ironrdp_egfx::CHANNEL_NAME,
            gfx::factory(&o.openh264, Arc::clone(&graphics)),
        );
    }
    let mut connector = ClientConnector::new(config::build(&o), client_addr).with_static_channel(dvc);
    if o.clipboard {
        connector.attach_static_channel(CliprdrClient::new(Box::new(clip::Backend(clip.clone()))));
    }
    let mut framed = Framed::new(tcp);
    let should_upgrade =
        ironrdp_blocking::connect_begin(&mut framed, &mut connector).map_err(|e| format!("negotiate: {e}"))?;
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
        resize: Mutex::new(None),
        dirty: Mutex::new(None),
        error: Mutex::new(String::new()),
        cert_sha256: Sha256::digest(&cert).into(),
        size: Mutex::new((0, 0)),
        clip,
        timeout,
        graphics,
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
    let mut st = s.state.lock().map_err(|_| "poisoned")?;
    let State::Secured { connector, mut framed, upgraded, public_key, server_name } =
        std::mem::replace(&mut *st, State::Closed)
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
    *s.size.lock().map_err(|_| "poisoned")? = (w, h);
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
    *st = State::Active {
        framed,
        stage: Box::new(stage),
        image,
        input: Database::new(),
        activation: result.activation_factory,
    };
    Ok(())
}

/// Reads and handles what the server sends for up to timeout_ms, and sends
/// what was queued. Returns FRDP_* bits, or -1 with the reason in
/// frdp_error. After FRDP_ENDED, frdp_error says why the session ended.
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
    let mut st = s.state.lock().map_err(|_| "poisoned")?;
    let State::Active { framed, stage, image, input, activation } = &mut *st else {
        return Err("not logged in".into());
    };
    let mut bits = 0;

    let queued = std::mem::take(&mut *s.queue.lock().map_err(|_| "poisoned")?);
    if !queued.is_empty() {
        let mut events = Vec::new();
        for q in queued {
            match q {
                Input::Op(op) => events.extend(input.apply([op])),
                Input::ReleaseAll => events.extend(input.release_all()),
                Input::Sync { scroll, num, caps } => {
                    events.push(ironrdp_input::synchronize_event(scroll, num, caps, false));
                }
            }
        }
        let outs = stage.process_fastpath_input(image, &events).map_err(|e| format!("input: {e}"))?;
        bits |= handle(s, framed, stage, image, activation, outs)?;
    }

    let resize = s.resize.lock().map_err(|_| "poisoned")?.take();
    if let Some((w, h)) = resize {
        // None: the server has no display control; the app scales instead.
        if let Some(frame) = stage.encode_resize(w, h, None, None) {
            let frame = frame.map_err(|e| format!("resize: {e}"))?;
            framed.write_all(&frame).map_err(|e| format!("write: {e}"))?;
        }
    }

    clipboard(s, framed, stage)?;

    let timeout = Duration::from_millis(u64::from(timeout_ms.max(1)));
    framed.get_inner_mut().0.sock.set_read_timeout(Some(timeout)).map_err(|e| e.to_string())?;
    // Read what has come, without waiting again after the first frame.
    loop {
        match framed.read_pdu() {
            Ok((action, payload)) => {
                tracing::trace!(?action, len = payload.len(), "frame");
                let outs = stage
                    .process(image, action, &payload, framed.last_read_at())
                    .map_err(|e| format!("session: {e}"))?;
                bits |= handle(s, framed, stage, image, activation, outs)?;
                bits |= follow_size(s, image)?;
                if bits & FRDP_ENDED != 0 {
                    break;
                }
                framed.get_inner_mut().0.sock.set_read_timeout(Some(Duration::from_millis(1))).ok();
            }
            Err(e) if matches!(e.kind(), io::ErrorKind::WouldBlock | io::ErrorKind::TimedOut) => break,
            Err(e) if matches!(e.kind(), io::ErrorKind::UnexpectedEof | io::ErrorKind::ConnectionReset) => {
                set_error(s, "the connection was closed");
                bits |= FRDP_ENDED;
                break;
            }
            Err(e) => return Err(format!("read: {e}")),
        }
    }
    if bits & FRDP_ENDED == 0 {
        clipboard(s, framed, stage)?;
    }
    if s.clip.lock().map_err(|_| "poisoned")?.changed {
        bits |= FRDP_CLIPBOARD;
    }
    if bits & FRDP_ENDED != 0 {
        *st = State::Closed;
    }
    Ok(bits)
}

/// Sends what the clipboard channel noted to do.
fn clipboard(s: &Session, framed: &mut Framed<TlsStream>, stage: &mut ActiveStage) -> Result<(), String> {
    let (announce, fetch, send, formats, response) = {
        let mut c = s.clip.lock().map_err(|_| "poisoned")?;
        if c.announce || c.fetch || c.send {
            tracing::debug!(ready = c.ready, c.announce, c.fetch, c.send, "clipboard to do");
        }
        if !c.ready {
            return Ok(());
        }
        let r = (c.announce, c.fetch, c.send, clip::formats(&c), clip::response(&c));
        c.announce = false;
        c.fetch = false;
        c.send = false;
        r
    };
    if !(announce || fetch || send) {
        return Ok(());
    }
    let Some(cliprdr) = stage.get_svc_processor_mut::<CliprdrClient>() else {
        return Ok(());
    };
    let mut messages = Vec::new();
    if send {
        messages.push(cliprdr.submit_format_data(response).map_err(|e| format!("clipboard: {e}"))?);
    }
    if announce {
        messages.push(cliprdr.initiate_copy(&formats).map_err(|e| format!("clipboard: {e}"))?);
    }
    if fetch {
        messages.push(
            cliprdr
                .initiate_paste(ironrdp_cliprdr::pdu::ClipboardFormatId::CF_UNICODETEXT)
                .map_err(|e| format!("clipboard: {e}"))?,
        );
    }
    for m in messages {
        let frame = stage.process_svc_processor_messages(m).map_err(|e| format!("clipboard: {e}"))?;
        if !frame.is_empty() {
            framed.write_all(&frame).map_err(|e| format!("write: {e}"))?;
        }
    }
    Ok(())
}

/// The graphics pipeline resizes the image as the server resets its
/// output, without a reactivation: report the new size, all of it to copy.
fn follow_size(s: &Session, image: &DecodedImage) -> Result<i32, String> {
    let now = (image.width(), image.height());
    let mut size = s.size.lock().map_err(|_| "poisoned")?;
    if *size == now || now.0 == 0 || now.1 == 0 {
        return Ok(0);
    }
    *size = now;
    if let Ok(mut d) = s.dirty.lock() {
        *d = Some(InclusiveRectangle { left: 0, top: 0, right: now.0 - 1, bottom: now.1 - 1 });
    }
    Ok(FRDP_RESIZED | FRDP_UPDATED)
}

fn mark_dirty(s: &Session, r: InclusiveRectangle) {
    if let Ok(mut d) = s.dirty.lock() {
        *d = Some(match d.take() {
            Some(old) => old.union(&r),
            None => r,
        });
    }
}

fn handle(
    s: &Session,
    framed: &mut Framed<TlsStream>,
    stage: &mut ActiveStage,
    image: &mut DecodedImage,
    activation: &ConnectionActivationFactory,
    outs: Vec<ActiveStageOutput>,
) -> Result<i32, String> {
    let mut bits = 0;
    for out in outs {
        match out {
            ActiveStageOutput::ResponseFrame(frame) => framed.write_all(&frame).map_err(|e| format!("write: {e}"))?,
            ActiveStageOutput::GraphicsUpdate(r) => {
                mark_dirty(s, r);
                bits |= FRDP_UPDATED;
            }
            ActiveStageOutput::Terminate(reason) => {
                set_error(
                    s,
                    match reason {
                        GracefulDisconnectReason::UserInitiated => "disconnected".to_owned(),
                        GracefulDisconnectReason::ServerInitiated => "the server ended the session".to_owned(),
                        GracefulDisconnectReason::Other(m) => m,
                    },
                );
                bits |= FRDP_ENDED;
            }
            ActiveStageOutput::DeactivateAll => {
                reactivate(s, framed, stage, image, activation)?;
                bits |= FRDP_RESIZED | FRDP_UPDATED;
            }
            _ => {}
        }
    }
    Ok(bits)
}

/// The Deactivation-Reactivation Sequence, as the server runs it to change
/// the desktop's size: a new image of the new size.
fn reactivate(
    s: &Session,
    framed: &mut Framed<TlsStream>,
    stage: &mut ActiveStage,
    image: &mut DecodedImage,
    activation: &ConnectionActivationFactory,
) -> Result<(), String> {
    framed.get_inner_mut().0.sock.set_read_timeout(Some(s.timeout)).map_err(|e| e.to_string())?;
    let mut seq = activation.create();
    let mut buf = WriteBuf::new();
    loop {
        buf.clear();
        let written = match seq.next_pdu_hint() {
            Some(hint) => {
                let pdu = framed.read_by_hint(hint).map_err(|e| format!("reactivate: {e}"))?;
                seq.step(&pdu, framed.last_read_at(), &mut buf)
            }
            None => seq.step_no_input(&mut buf),
        }
        .map_err(|e| format!("reactivate: {e}"))?;
        if let Some(n) = written.size() {
            framed.write_all(&buf[..n]).map_err(|e| format!("write: {e}"))?;
        }
        if let ConnectionActivationState::Finalized {
            desktop_size,
            share_id,
            enable_server_pointer,
            pointer_software_rendering,
            static_channel_chunk_size,
            ..
        } = seq.connection_activation_state()
        {
            *image = DecodedImage::new(PixelFormat::RgbA32, desktop_size.width, desktop_size.height);
            if !stage.reactivate(
                seq.io_channel_id(),
                seq.user_channel_id(),
                share_id,
                enable_server_pointer,
                pointer_software_rendering,
                static_channel_chunk_size,
            ) {
                return Err("reactivate: invalid static channel chunk size".into());
            }
            *s.size.lock().map_err(|_| "poisoned")? = (desktop_size.width, desktop_size.height);
            if let Ok(mut d) = s.dirty.lock() {
                *d = None;
            }
            return Ok(());
        }
        if let ConnectionActivationState::Redirected { .. } = seq.connection_activation_state() {
            return Err("the server redirected the connection, which is not supported".into());
        }
    }
}

/// The highest graphics mode that produced pixels so far, not just a
/// capability negotiated with the server.
///
/// # Safety
/// s is from frdp_connect.
#[unsafe(no_mangle)]
pub unsafe extern "C" fn frdp_graphics(s: *const Session) -> i32 {
    guard(FRDP_BITMAPS, || unsafe { &*s }.graphics.load(std::sync::atomic::Ordering::Relaxed))
}

/// The desktop's size in pixels.
///
/// # Safety
/// s is from frdp_connect; w and h are valid.
#[unsafe(no_mangle)]
pub unsafe extern "C" fn frdp_size(s: *const Session, w: *mut u32, h: *mut u32) {
    guard((), || {
        let (sw, sh) = unsafe { &*s }.size.lock().map(|g| *g).unwrap_or((0, 0));
        unsafe {
            *w = u32::from(sw);
            *h = u32::from(sh);
        }
    })
}

/// Copies the pixels that changed since the last call into dst, an RGBA
/// image of dw×dh pixels with stride bytes a row, and reports the
/// rectangle copied (x, y, width, height in out[0..4]). Returns 1 when
/// something changed, 0 when nothing did, and -1 when dw×dh is not the
/// desktop's size (after a resize): the change waits for a dst of the new
/// size.
///
/// # Safety
/// s is from frdp_connect; dst holds stride*dh bytes; out holds 4.
#[unsafe(no_mangle)]
pub unsafe extern "C" fn frdp_copy(s: *mut Session, dst: *mut u8, dw: u32, dh: u32, stride: usize, out: *mut u32) -> i32 {
    let s = unsafe { &*s };
    guard(0, || {
        let Ok(st) = s.state.lock() else { return 0 };
        let State::Active { image, .. } = &*st else { return 0 };
        let (iw, ih) = (usize::from(image.width()), usize::from(image.height()));
        if dw as usize != iw || dh as usize != ih || stride < iw * 4 {
            return -1;
        }
        let Some(r) = s.dirty.lock().ok().and_then(|mut d| d.take()) else { return 0 };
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

fn queue(s: *mut Session, items: impl IntoIterator<Item = Input>) {
    let s = unsafe { &*s };
    guard((), || {
        if let Ok(mut q) = s.queue.lock() {
            q.extend(items);
        }
    })
}

/// Queues a key, by its PC/AT set 1 scancode (0xE0xx for extended keys).
///
/// # Safety
/// s is from frdp_connect.
#[unsafe(no_mangle)]
pub unsafe extern "C" fn frdp_key(s: *mut Session, scancode: u16, down: i32) {
    let sc = Scancode::from_u16(scancode);
    queue(s, [Input::Op(if down != 0 { Operation::KeyPressed(sc) } else { Operation::KeyReleased(sc) })]);
}

/// Queues a character typed, for keys that have no scancode here.
///
/// # Safety
/// s is from frdp_connect.
#[unsafe(no_mangle)]
pub unsafe extern "C" fn frdp_unicode(s: *mut Session, ch: u32, down: i32) {
    if let Some(c) = char::from_u32(ch) {
        queue(
            s,
            [Input::Op(if down != 0 { Operation::UnicodeKeyPressed(c) } else { Operation::UnicodeKeyReleased(c) })],
        );
    }
}

/// Releases every key and button held, as when the window loses focus.
///
/// # Safety
/// s is from frdp_connect.
#[unsafe(no_mangle)]
pub unsafe extern "C" fn frdp_release_all(s: *mut Session) {
    queue(s, [Input::ReleaseAll]);
}

/// Sets the lock keys' state on the server, as when the window gets focus.
///
/// # Safety
/// s is from frdp_connect.
#[unsafe(no_mangle)]
pub unsafe extern "C" fn frdp_sync_locks(s: *mut Session, scroll: i32, num: i32, caps: i32) {
    queue(s, [Input::Sync { scroll: scroll != 0, num: num != 0, caps: caps != 0 }]);
}

/// Queues the pointer moving to (x, y), in desktop pixels.
///
/// # Safety
/// s is from frdp_connect.
#[unsafe(no_mangle)]
pub unsafe extern "C" fn frdp_mouse_move(s: *mut Session, x: u16, y: u16) {
    queue(s, [Input::Op(Operation::MouseMove(MousePosition { x, y }))]);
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
    queue(
        s,
        [Input::Op(if down != 0 { Operation::MouseButtonPressed(b) } else { Operation::MouseButtonReleased(b) })],
    );
}

/// Queues wheel rotation, in units of 1/120 of a notch; vertical 0 is the
/// horizontal wheel.
///
/// # Safety
/// s is from frdp_connect.
#[unsafe(no_mangle)]
pub unsafe extern "C" fn frdp_wheel(s: *mut Session, vertical: i32, units: i16) {
    queue(s, [Input::Op(Operation::WheelRotations(WheelRotations { is_vertical: vertical != 0, rotation_units: units }))]);
}

/// Asks the server to change the desktop to w×h pixels, which it does
/// when it has display control (Windows 8.1 and Server 2012 R2 and later):
/// frdp_poll then reports FRDP_RESIZED. The width is made even, and both
/// kept within 200 and 8192.
///
/// # Safety
/// s is from frdp_connect.
#[unsafe(no_mangle)]
pub unsafe extern "C" fn frdp_resize(s: *mut Session, w: u32, h: u32) {
    let s = unsafe { &*s };
    guard((), || {
        let w = w.clamp(200, 8192) & !1;
        let h = h.clamp(200, 8192);
        if let Ok(mut r) = s.resize.lock() {
            *r = Some((w, h));
        }
    })
}

/// Offers text (UTF-8, NUL-terminated) as what this computer's clipboard
/// holds; null clears it.
///
/// # Safety
/// s is from frdp_connect; text is null or NUL-terminated.
#[unsafe(no_mangle)]
pub unsafe extern "C" fn frdp_clipboard_set(s: *mut Session, text: *const c_char) {
    let s = unsafe { &*s };
    guard((), || {
        let t = (!text.is_null()).then(|| unsafe { CStr::from_ptr(text) }.to_string_lossy().into_owned());
        if let Ok(mut c) = s.clip.lock() {
            c.local = t;
            c.announce = true;
        }
    })
}

/// Copies the text the server's clipboard holds, NUL-terminated, into buf
/// when it fits, and returns its length in bytes without the NUL, or -1
/// when there is none. Call it again with a larger buf when the length is
/// len or more; the text stays until the next copy on the server.
///
/// # Safety
/// s is from frdp_connect; buf has room for len bytes.
#[unsafe(no_mangle)]
pub unsafe extern "C" fn frdp_clipboard_get(s: *mut Session, buf: *mut c_char, len: usize) -> isize {
    let s = unsafe { &*s };
    guard(-1, || {
        let Ok(mut c) = s.clip.lock() else { return -1 };
        let Some(t) = c.remote.clone() else { return -1 };
        if t.len() < len {
            unsafe { write_cstr(&t, buf, len) };
            c.changed = false;
        }
        t.len() as isize
    })
}

/// Copies the last error into buf, NUL-terminated.
///
/// # Safety
/// s is from frdp_connect; buf has room for len bytes.
#[unsafe(no_mangle)]
pub unsafe extern "C" fn frdp_error(s: *const Session, buf: *mut c_char, len: usize) {
    guard((), || {
        let msg = unsafe { &*s }.error.lock().map(|e| e.clone()).unwrap_or_default();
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
        let Ok(mut st) = s.state.lock() else { return };
        match &mut *st {
            State::Active { framed, stage, .. } => {
                if let Ok(outs) = stage.graceful_shutdown() {
                    for out in outs {
                        if let ActiveStageOutput::ResponseFrame(f) = out {
                            let _ = framed.write_all(&f);
                        }
                    }
                }
                let _ = framed.get_inner_mut().0.sock.shutdown(std::net::Shutdown::Both);
            }
            State::Secured { framed, .. } => {
                let _ = framed.get_inner_mut().0.sock.shutdown(std::net::Shutdown::Both);
            }
            State::Closed => {}
        }
    })
}
