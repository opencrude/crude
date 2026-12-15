//! Crude's Mermaid engine: merman, compiled to WebAssembly.
//!
//! One module instance per diagram. No WASI, filesystem, system fonts or
//! imports. Go writes each input into the returned buffer before the next
//! call: first the fonts, one call to font each, then the diagram source.
//! render replaces the source with an SVG document whose text is outlined as
//! paths, so the SVG engine draws it with no fonts of its own.

use merman::svg::export::NativeFontContext;
use merman::{LayoutBackend, OperationControl, Renderer};
use std::cell::RefCell;

#[derive(Default)]
struct State {
    input: Vec<u8>,
    fonts: Vec<Vec<u8>>,
}

thread_local! {
    static STATE: RefCell<State> = RefCell::default();
}

// Return a buffer of len bytes for the next input.
#[no_mangle]
pub extern "C" fn input(len: usize) -> *mut u8 {
    STATE.with_borrow_mut(|state| {
        state.input.clear();
        state.input.resize(len, 0);
        state.input.as_mut_ptr()
    })
}

// The start of the buffer, to read a result.
#[no_mangle]
pub extern "C" fn input_ptr() -> *const u8 {
    STATE.with_borrow(|state| state.input.as_ptr())
}

// Keep the font file in the buffer. The first font is the first choice for
// labels; later fonts fill in missing glyphs.
#[no_mangle]
pub extern "C" fn font() {
    STATE.with_borrow_mut(|state| {
        let data = std::mem::take(&mut state.input);
        state.fonts.push(data);
    })
}

// Lay out and draw the Mermaid source in the buffer. Return the length of the
// SVG that replaces it, or 0 when the diagram has an error, whose message
// replaces it instead. Read either from input_ptr; input_len is the length.
#[no_mangle]
pub extern "C" fn render() -> usize {
    STATE.with_borrow_mut(|state| {
        let source = String::from_utf8_lossy(&state.input).into_owned();
        let fonts = std::mem::take(&mut state.fonts);
        match draw(&source, fonts) {
            Ok(svg) => {
                state.input = svg.into_bytes();
                state.input.len()
            }
            Err(message) => {
                state.input = message.into_bytes();
                0
            }
        }
    })
}

// The length of the buffer: the SVG, or the message of a failed render.
#[no_mangle]
pub extern "C" fn input_len() -> usize {
    STATE.with_borrow(|state| state.input.len())
}

fn draw(source: &str, fonts: Vec<Vec<u8>>) -> Result<String, String> {
    let control = OperationControl::new();
    let fonts = NativeFontContext::from_font_bytes(fonts, Default::default(), &control)
        .map_err(|err| err.to_string())?;
    let renderer = Renderer::builder()
        .with_default_layout(LayoutBackend::Dagre)
        .with_native_font_context(fonts)
        .map_err(|err| err.to_string())?
        .build()
        .map_err(|err| err.to_string())?;
    let output = renderer
        .render_outlined_svg(source)
        .map_err(|err| err.to_string())?;
    Ok(output.svg().to_string())
}
