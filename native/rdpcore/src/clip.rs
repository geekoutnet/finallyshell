//! Text on the clipboard, both ways, over the cliprdr channel.
//!
//! The channel calls the backend while it handles what the server sends;
//! the backend only notes what to do, and `lib::poll` does it afterwards
//! through the channel, which the backend cannot reach.

use std::sync::{Arc, Mutex};

use ironrdp_cliprdr::backend::CliprdrBackend;
use ironrdp_cliprdr::pdu::{
    ClipboardFormat, ClipboardFormatId, ClipboardGeneralCapabilityFlags, FileContentsRequest, FileContentsResponse,
    FormatDataRequest, FormatDataResponse, LockDataId, OwnedFormatDataResponse,
};

/// What the backend and the app share.
#[derive(Debug, Default)]
pub(crate) struct Clip {
    /// Text copied on this computer, offered to the server.
    pub local: Option<String>,
    /// Text copied on the server, for the app to read.
    pub remote: Option<String>,
    /// The app set new local text: announce it.
    pub announce: bool,
    /// The channel is ready.
    pub ready: bool,
    /// The server copied text: ask for it.
    pub fetch: bool,
    /// The server asked for our text.
    pub send: bool,
    /// New remote text came.
    pub changed: bool,
}

pub(crate) type Shared = Arc<Mutex<Clip>>;

#[derive(Debug)]
pub(crate) struct Backend(pub Shared);

impl ironrdp_core::AsAny for Backend {
    fn as_any(&self) -> &dyn core::any::Any {
        self
    }
    fn as_any_mut(&mut self) -> &mut dyn core::any::Any {
        self
    }
}

impl CliprdrBackend for Backend {
    fn temporary_directory(&self) -> &str {
        ""
    }

    fn client_capabilities(&self) -> ClipboardGeneralCapabilityFlags {
        ClipboardGeneralCapabilityFlags::empty()
    }

    fn on_ready(&mut self) {
        tracing::debug!("cliprdr backend: on_ready");
        let mut c = self.0.lock().unwrap();
        c.ready = true;
        c.announce = true;
    }

    fn on_request_format_list(&mut self) {
        tracing::debug!("cliprdr backend: on_request_format_list");
        // The server's Monitor Ready comes as this: the channel is ready
        // for our format list, before on_ready.
        let mut c = self.0.lock().unwrap();
        c.ready = true;
        c.announce = true;
    }

    fn on_process_negotiated_capabilities(&mut self, _: ClipboardGeneralCapabilityFlags) {}

    fn on_remote_copy(&mut self, formats: &[ClipboardFormat]) {
        tracing::debug!("cliprdr backend: on_remote_copy");
        if formats.iter().any(|f| f.id() == ClipboardFormatId::CF_UNICODETEXT) {
            self.0.lock().unwrap().fetch = true;
        }
    }

    fn on_format_data_request(&mut self, _: FormatDataRequest) {
        tracing::debug!("cliprdr backend: on_format_data_request");
        self.0.lock().unwrap().send = true;
    }

    fn on_format_data_response(&mut self, response: FormatDataResponse<'_>) {
        tracing::debug!("cliprdr backend: on_format_data_response");
        if response.is_error() {
            return;
        }
        if let Ok(text) = response.to_unicode_string() {
            let mut c = self.0.lock().unwrap();
            c.remote = Some(text);
            c.changed = true;
        }
    }

    fn on_file_contents_request(&mut self, _: FileContentsRequest) {}

    fn on_file_contents_response(&mut self, _: FileContentsResponse<'_>) {}

    fn on_lock(&mut self, _: LockDataId) {}

    fn on_unlock(&mut self, _: LockDataId) {}
}

/// The formats announced for the local text: none without any.
pub(crate) fn formats(c: &Clip) -> Vec<ClipboardFormat> {
    match c.local {
        Some(_) => vec![ClipboardFormat::new(ClipboardFormatId::CF_UNICODETEXT)],
        None => Vec::new(),
    }
}

/// The answer to the server's request for our text.
pub(crate) fn response(c: &Clip) -> OwnedFormatDataResponse {
    match &c.local {
        Some(t) => OwnedFormatDataResponse::new_unicode_string(t),
        None => OwnedFormatDataResponse::new_error(),
    }
}
