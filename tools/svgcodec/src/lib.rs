//! One module instance per image. No WASI, filesystem, system fonts or imports.
//! Go writes each input into the returned buffer before the next call, and
//! copies the final premultiplied RGBA pixels before dropping the instance.
//!
//! A formula takes one extra step before parse: math turns TeX into an SVG
//! document in the same buffer and registers KaTeX's fonts for it.

use resvg::{tiny_skia, usvg};
use std::cell::RefCell;
use std::sync::Arc;

#[derive(Default)]
struct Document {
    input: Vec<u8>,
    fonts: usvg::fontdb::Database,
    tree: Option<usvg::Tree>,
}

thread_local! {
    static DOC: RefCell<Document> = RefCell::default();
}

#[no_mangle]
pub extern "C" fn input(len: usize) -> *mut u8 {
    DOC.with_borrow_mut(|doc| {
        doc.input.resize(len, 0);
        doc.input.as_mut_ptr()
    })
}

#[no_mangle]
pub extern "C" fn font() {
    DOC.with_borrow_mut(|doc| doc.fonts.load_font_data(std::mem::take(&mut doc.input)));
}

// Return the intrinsic width and height as two f32s, or zero on parse failure.
#[no_mangle]
pub extern "C" fn parse() -> u64 {
    DOC.with_borrow_mut(|doc| {
        let mut db = std::mem::take(&mut doc.fonts);
        db.set_sans_serif_family("DejaVu Sans");
        db.set_serif_family("DejaVu Serif");
        db.set_monospace_family("DejaVu Sans Mono");
        let fonts = usvg::FontdbResolver::new(move || db);
        let opts = usvg::Options {
            font_family: "DejaVu Sans".into(),
            font_size: 16.0,
            max_depth: 64,
            ..Default::default()
        };
        let resolvers = usvg::Resolvers {
            font: &fonts,
            image_href: usvg::ImageHrefResolver {
                resolve_string: Box::new(|_, _, _| None),
                ..Default::default()
            },
        };
        let Ok(tree) = usvg::Tree::from_data(&doc.input, &opts, &resolvers) else {
            return 0;
        };
        let size = tree.size();
        doc.tree = Some(tree);
        (u64::from(size.width().to_bits()) << 32) | u64::from(size.height().to_bits())
    })
}

#[no_mangle]
pub extern "C" fn render(width: u32, height: u32) -> *const u8 {
    DOC.with_borrow_mut(|doc| {
        let tree = doc.tree.take().unwrap();
        let mut canvas = tiny_skia::Pixmap::new(width, height).unwrap();
        let scale = tiny_skia::Transform::from_scale(
            width as f32 / tree.size().width(),
            height as f32 / tree.size().height(),
        );
        resvg::render(&tree, scale, &mut canvas.as_mut());
        doc.input = canvas.take();
        doc.input.as_ptr()
    })
}

// Lay out the TeX in the input buffer with KaTeX and replace it with an SVG
// document at one user unit per em. ink is the formula's default color as
// 0xRRGGBBAA. A display formula with width_em > 0 is centered in a block that
// wide, with its tag against the right edge. Return the formula's height and
// depth below the baseline in ems, as two f32s; zero when the TeX has an error,
// whose message then replaces the input (read it with input_len).
#[no_mangle]
pub extern "C" fn math(display: u32, ink: u32, width_em: f32) -> u64 {
    DOC.with_borrow_mut(|doc| {
        let tex = String::from_utf8_lossy(&doc.input).into_owned();
        let ctx = katex_native::katex::KatexContext::default();
        let layout = match katex_native::layout(&ctx, &tex, display != 0) {
            Ok(layout) => layout,
            Err(err) => {
                doc.input = err.to_string().into_bytes();
                return 0;
            }
        };
        let color = format!(
            "rgba({},{},{},{})",
            ink >> 24,
            (ink >> 16) & 0xff,
            (ink >> 8) & 0xff,
            f64::from(ink & 0xff) / 255.0
        );
        let svg = if display != 0 && width_em > 0.0 {
            katex_native::svg::to_svg_display(&layout, 1.0, &color, f64::from(width_em))
        } else {
            katex_native::svg::to_svg(&layout, 1.0, &color)
        };
        doc.input = svg.into_bytes();
        // Every KaTeX file claims to be upright and regular. Register each
        // face under its real style, as KaTeX's stylesheet does.
        for file in katex_native::FONTS {
            doc.fonts.push_face_info(usvg::fontdb::FaceInfo {
                id: usvg::fontdb::ID::dummy(),
                source: usvg::fontdb::Source::Binary(Arc::new(file.data)),
                index: 0,
                families: vec![(file.font.family.name().to_owned(), usvg::fontdb::Language::English_UnitedStates)],
                post_script_name: file.postscript_name(),
                style: if file.font.italic { usvg::fontdb::Style::Italic } else { usvg::fontdb::Style::Normal },
                weight: if file.font.bold { usvg::fontdb::Weight::BOLD } else { usvg::fontdb::Weight::NORMAL },
                stretch: usvg::fontdb::Stretch::Normal,
                monospaced: false,
            });
        }
        let height = layout.height.max(layout.tag.as_ref().map_or(0.0, |tag| tag.height)) as f32;
        let depth = layout.depth.max(layout.tag.as_ref().map_or(0.0, |tag| tag.depth)) as f32;
        (u64::from(height.to_bits()) << 32) | u64::from(depth.max(0.0).to_bits())
    })
}

// The length of the input buffer: an error message after a failed step.
#[no_mangle]
pub extern "C" fn input_len() -> usize {
    DOC.with_borrow(|doc| doc.input.len())
}

// The start of the input buffer, to read a message.
#[no_mangle]
pub extern "C" fn input_ptr() -> *const u8 {
    DOC.with_borrow(|doc| doc.input.as_ptr())
}
