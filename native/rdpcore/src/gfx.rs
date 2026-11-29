//! The graphics pipeline (MS-RDPEGFX): the server sends its picture with
//! modern codecs, ClearCodec and RemoteFX Progressive, and H.264 when the
//! client has a decoder: on Windows the one Windows ships (Media
//! Foundation), elsewhere Cisco's OpenH264, which the app downloads from
//! Cisco and names in the options (Cisco's license covers its own builds).
//! Without a decoder the pipeline advertises no H.264, and the server sends
//! the other codecs.

use std::sync::atomic::{AtomicI32, Ordering};
use std::sync::{Arc, Mutex};

use ironrdp_egfx::client::{BitmapUpdate, GraphicsPipelineClient, GraphicsPipelineHandler};
use ironrdp_egfx::decode::{DecodedFrame, DecoderError, DecoderResult, H264Decoder, Yuv420Frame};
use ironrdp_egfx::pdu::Codec1Type;

// The session's compositor draws the updates. Only record codecs that
// actually produced pixels, not those advertised during negotiation.
struct Handler(Arc<AtomicI32>);

impl GraphicsPipelineHandler for Handler {
    fn on_bitmap_updated(&mut self, update: &BitmapUpdate) {
        if update.data.is_empty() {
            return;
        }
        let kind = match update.codec_id {
            Codec1Type::Avc420 => crate::FRDP_GFX_AVC420,
            Codec1Type::Avc444 | Codec1Type::Avc444v2 => crate::FRDP_GFX_AVC444,
            _ => crate::FRDP_GFX,
        };
        if self.0.fetch_max(kind, Ordering::Relaxed) < kind {
            tracing::debug!(codec = ?update.codec_id, "decoded Remote Desktop graphics");
        }
    }
}

// Keep the decoder and its dynamic library alive across channel reopenings.
// The new graphics processor resets its surfaces and the decoder when the
// server sends ResetGraphics.
#[derive(Clone)]
struct SharedDecoder(Arc<Mutex<Box<dyn H264Decoder>>>);

impl H264Decoder for SharedDecoder {
    fn decode(&mut self, data: &[u8]) -> DecoderResult<DecodedFrame> {
        self.0
            .lock()
            .map_err(|_| DecoderError::msg("decoder lock poisoned"))?
            .decode(data)
    }

    fn decode_yuv420(&mut self, data: &[u8]) -> DecoderResult<Yuv420Frame> {
        self.0
            .lock()
            .map_err(|_| DecoderError::msg("decoder lock poisoned"))?
            .decode_yuv420(data)
    }

    fn supports_yuv420(&self) -> bool {
        self.0.lock().is_ok_and(|d| d.supports_yuv420())
    }

    fn wait_until_ready(&mut self) -> bool {
        self.0.lock().is_ok_and(|mut d| d.wait_until_ready())
    }

    fn reset(&mut self) {
        if let Ok(mut d) = self.0.lock() {
            d.reset();
        }
    }
}

pub(crate) fn factory(
    openh264: &str,
    graphics: Arc<AtomicI32>,
) -> impl FnMut() -> GraphicsPipelineClient + use<> {
    let decoder = decoder(openh264).map(|decoder| SharedDecoder(Arc::new(Mutex::new(decoder))));
    move || {
        let decoder = decoder
            .as_ref()
            .map(|d| Box::new(d.clone()) as Box<dyn H264Decoder>);
        GraphicsPipelineClient::new(Box::new(Handler(Arc::clone(&graphics))), decoder)
    }
}

fn decoder(openh264: &str) -> Option<Box<dyn H264Decoder>> {
    #[cfg(windows)]
    {
        use ironrdp_egfx_native::{MediaFoundationH264Decoder, YuvMatrix};
        match MediaFoundationH264Decoder::new(YuvMatrix::Bt601Limited) {
            Ok(d) => return Some(Box::new(d)),
            // Windows N editions without the Media Feature Pack.
            Err(e) => tracing::warn!(error = %e, "no Media Foundation H.264 decoder"),
        }
    }
    if openh264.is_empty() {
        return None;
    }
    use ironrdp_egfx::decode::{OpenH264Decoder, YuvMatrix};
    // It refuses a library whose SHA-256 is not one of Cisco's builds.
    match OpenH264Decoder::from_library_path(std::path::Path::new(openh264)) {
        Ok(d) => Some(Box::new(d.with_yuv_matrix(YuvMatrix::Bt601Limited))),
        Err(e) => {
            tracing::warn!(error = %e, path = openh264, "OpenH264 does not load");
            None
        }
    }
}
