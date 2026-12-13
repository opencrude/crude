//! One module instance per image. No WASI, filesystem, system fonts or imports.
//! Go writes each input into the returned buffer before the next call, and
//! copies the final premultiplied RGBA pixels before dropping the instance.

use resvg::{tiny_skia, usvg};
use std::cell::RefCell;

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
