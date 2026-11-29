//! The connector's configuration for a connection's options.

use ironrdp_connector::{Config, Credentials, DesktopSize};
use ironrdp_pdu::gcc::{ConnectionType, KeyboardType};
use ironrdp_pdu::rdp::capability_sets::MajorPlatformType;
use ironrdp_pdu::rdp::client_info::{CompressionType, PerformanceFlags, TimezoneInfo};

use crate::ConnectOptions;

/// Splits DOMAIN\user, as the app's editor accepts it.
fn split_login<'a>(user: &'a str, domain: &'a str) -> (&'a str, &'a str) {
    match user.split_once('\\') {
        Some((d, u)) => (u, d),
        None => (user, domain),
    }
}

#[allow(deprecated)]
pub(crate) fn build(o: &ConnectOptions) -> Config {
    let (user, domain) = split_login(&o.user, &o.domain);
    Config {
        credentials: Credentials::UsernamePassword { username: user.to_owned(), password: o.password.clone() },
        domain: (!domain.is_empty()).then(|| domain.to_owned()),
        enable_tls: true,
        enable_credssp: o.nla,
        enable_standard_rdp_security: false,
        keyboard_type: KeyboardType::IBM_ENHANCED,
        keyboard_subtype: 0,
        keyboard_layout: 0,
        keyboard_functional_keys_count: 12,
        connection_type: ConnectionType::Lan,
        ime_file_name: String::new(),
        dig_product_id: String::new(),
        desktop_size: DesktopSize { width: o.width, height: o.height },
        monitor_layout: None,
        bitmap: None,
        client_build: 0,
        client_name: if o.client_name.is_empty() { "finallyshell".to_owned() } else { o.client_name.clone() },
        client_dir: r"C:\Windows\System32\mstscax.dll".to_owned(),
        #[cfg(windows)]
        platform: MajorPlatformType::WINDOWS,
        #[cfg(target_os = "macos")]
        platform: MajorPlatformType::MACINTOSH,
        #[cfg(not(any(windows, target_os = "macos")))]
        platform: MajorPlatformType::UNIX,
        enable_server_pointer: false,
        request_data: None,
        // As mstsc: with a password, servers without NLA log in with it too.
        autologon: !o.password.is_empty(),
        enable_audio_playback: false,
        enable_audio_capture: false,
        // EGFX has its own graphics compression. Do not negotiate classic
        // bulk compression with it: xrdp can flag Font Map as compressed
        // after resizing, which IronRDP's activation sequence cannot read.
        compression_type: (!o.graphics).then_some(CompressionType::Rdp61),
        pointer_software_rendering: false,
        multitransport_flags: None,
        support_dyn_vc_gfx_protocol: o.graphics,
        performance_flags: PerformanceFlags::default(),
        desktop_scale_factor: 0,
        desktop_physical_size: None,
        desktop_orientation: None,
        device_scale_factor: None,
        monitor_extended_layout: None,
        relative_mouse_input: false,
        hardware_id: None,
        license_cache: None,
        timezone_info: TimezoneInfo::default(),
        alternate_shell: o.program.clone(),
        work_dir: o.program_folder.clone(),
        remote_application_mode: false,
        rail_support_level: ironrdp_pdu::rdp::capability_sets::RailSupportLevel::empty(),
    }
}
