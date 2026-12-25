//! Crude's Typst engine: the Typst compiler, compiled to WebAssembly.
//!
//! Each part starts with an empty input filesystem. No WASI, network or
//! imports. The fonts are Typst's own, built into the module. Go writes the
//! source into the returned buffer, then calls render. render replaces the
//! source with an SVG document whose text is drawn as paths, so the SVG
//! engine draws it with no fonts of its own. A source that does not compile
//! gives its first error instead. baseline then gives where the first line
//! of text sits, so a picture in a line of text lines up with it.

use std::cell::{Cell, RefCell};
use std::collections::HashMap;
use std::sync::OnceLock;
use typst::diag::{FileError, FileResult};
use typst::foundations::{Bytes, Datetime, Duration};
use typst::layout::{Abs, Frame, FrameItem};
use typst::syntax::{FileId, RootedPath, Source, VirtualPath, VirtualRoot};
use typst::text::{Font, FontBook};
use typst::utils::LazyHash;
use typst::visualize::Paint;
use typst::{Library, LibraryExt, World};
use typst_layout::PagedDocument;

// A virtual file cannot change during a preview. Typst may request the
// same source many times, including while resolving nested imports. Keep
// the parsed tree with the bytes, but never parse images or data eagerly.
struct InputFile {
    data: Bytes,
    source: OnceLock<FileResult<Source>>,
}

#[derive(Default)]
struct State {
    input: Vec<u8>,
    files: HashMap<FileId, InputFile>,
    // Parsed inputs from the preceding job. World cannot see these. The
    // host can remount a bundled package only after the current part asks
    // for it and passes the normal import checks and budgets.
    parked: HashMap<FileId, InputFile>,
    // The folder of the document in the project, without slashes around it.
    folder: String,
    // The first text baseline and the height of the first page, in
    // thousandths of a point.
    baseline: usize,
    height: usize,
}

thread_local! {
    static DATE_WINDOW: Cell<(i64, i64)> = const { Cell::new((i64::MIN, i64::MAX)) };
    static STATE: RefCell<State> = RefCell::default();
    static FONTS: (LazyHash<FontBook>, Vec<Font>) = load_fonts();
    static LIBRARY: LazyHash<Library> = LazyHash::new(Library::default());
}

// Typst's default fonts for text, math and raw text. Typst bundles more
// (other weights, New Computer Modern for text), but a picture in a
// Markdown or Typst document seldom asks for them, and leaving them out
// halves the size of the module. A missing font falls back to these.
macro_rules! font {
    ($name:literal) => {
        include_bytes!(concat!(env!("TYPST_FONTS"), "/", $name)).as_slice()
    };
}

const FONT_FILES: [&[u8]; 9] = [
    font!("LibertinusSerif-Regular.otf"),
    font!("LibertinusSerif-Bold.otf"),
    font!("LibertinusSerif-Italic.otf"),
    font!("LibertinusSerif-BoldItalic.otf"),
    font!("NewCMMath-Regular.otf"),
    font!("DejaVuSansMono.ttf"),
    font!("DejaVuSansMono-Bold.ttf"),
    font!("DejaVuSansMono-Oblique.ttf"),
    font!("DejaVuSansMono-BoldOblique.ttf"),
];

fn load_fonts() -> (LazyHash<FontBook>, Vec<Font>) {
    let fonts: Vec<Font> = FONT_FILES
        .iter()
        .flat_map(|data| Font::iter(Bytes::new(*data)))
        .collect();
    let book = FontBook::from_fonts(&fonts);
    (LazyHash::new(book), fonts)
}

// Start with an empty virtual filesystem. Keep bounded incremental compiler
// state, not the last part's authority to resolve a path.
#[no_mangle]
pub extern "C" fn begin_part() {
    STATE.with_borrow_mut(|s| {
        s.parked = std::mem::take(&mut s.files);
        s.input.clear();
        s.folder.clear();
        s.baseline = 0;
        s.height = 0;
    });
    DATE_WINDOW.set((i64::MIN, i64::MAX));
    comemo::evict(2);
}

// Only the Go owner calls this after resolving the same immutable bundled
// archive. Project files and downloaded packages never take this path.
#[no_mangle]
pub extern "C" fn mount_bundle() -> usize {
    STATE.with_borrow_mut(|s| {
        let Some(package) = std::str::from_utf8(&s.input)
            .ok()
            .and_then(|v| v.parse().ok())
        else {
            return 0;
        };
        let root = VirtualRoot::Package(package);
        let mut mounted = 0;
        for (id, file) in s.parked.extract_if(|id, _| id.root() == &root) {
            s.files.insert(id, file);
            mounted += 1;
        }
        mounted
    })
}

// Take the document's folder in the project from the buffer. Relative paths
// in the part start there, so "../images/a.png" finds the file that it finds
// for the document on disk.
#[no_mangle]
pub extern "C" fn set_folder() {
    STATE.with_borrow_mut(|s| s.folder = String::from_utf8_lossy(&s.input).into_owned());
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

// The length of the buffer: the SVG, or the message of a failed render.
#[no_mangle]
pub extern "C" fn input_len() -> usize {
    STATE.with_borrow(|state| state.input.len())
}

// The host supplies a virtual file as spec NUL path NUL bytes. An empty
// spec denotes the project. Typst resolves paths and validates manifests.
#[no_mangle]
pub extern "C" fn add_file() -> usize {
    STATE.with_borrow_mut(|state| {
        let mut parts = state.input.splitn(3, |b| *b == 0);
        let (Some(spec), Some(path), Some(data)) = (parts.next(), parts.next(), parts.next())
        else {
            return 0;
        };
        let (Ok(spec), Ok(path)) = (std::str::from_utf8(spec), std::str::from_utf8(path)) else {
            return 0;
        };
        let root = if spec.is_empty() {
            VirtualRoot::Project
        } else if let Ok(package) = spec.parse() {
            VirtualRoot::Package(package)
        } else {
            return 0;
        };
        let Ok(path) = VirtualPath::new(path) else {
            return 0;
        };
        let id = RootedPath::new(root, path).intern();
        state.files.insert(
            id,
            InputFile {
                data: Bytes::new(data.to_vec()),
                source: OnceLock::new(),
            },
        );
        1
    })
}

// Compile the Typst source in the buffer and draw its pages. Return the
// length of the SVG that replaces it, or 0 when the source has an error,
// whose message replaces it instead. usize::MAX requests one package or
// project file. No guest code can initiate I/O.
#[no_mangle]
pub extern "C" fn render(unix_seconds: i64, local_offset: i32) -> usize {
    STATE.with_borrow_mut(|state| {
        let source = String::from_utf8_lossy(&state.input).into_owned();
        let missing = OnceLock::new();
        let main = format!("/{}/__preview__.typ", state.folder);
        match draw(source, &main, &state.files, &missing, unix_seconds, local_offset) {
            Ok((svg, baseline, height)) => {
                state.baseline = (baseline.to_pt() * 1000.0).max(0.0) as usize;
                state.height = (height.to_pt() * 1000.0).max(0.0) as usize;
                state.input = svg.into_bytes();
                state.input.len()
            }
            Err(message) => {
                if let Some(request) = missing.into_inner() {
                    state.input = request.into_bytes();
                    return usize::MAX;
                }
                state.input = message.into_bytes();
                0
            }
        }
    })
}

// Intersection of the UTC intervals during which every observed today()
// call would return the same date, including explicit duration offsets.
#[no_mangle]
pub extern "C" fn date_from() -> i64 {
    DATE_WINDOW.get().0
}
#[no_mangle]
pub extern "C" fn date_until() -> i64 {
    DATE_WINDOW.get().1
}

// The baseline of the first line of text on the first page, from its top,
// in thousandths of a point. It is 0 when the page has no text.
#[no_mangle]
pub extern "C" fn baseline() -> usize {
    STATE.with_borrow(|state| state.baseline)
}

// The height of the first page in thousandths of a point.
#[no_mangle]
pub extern "C" fn height() -> usize {
    STATE.with_borrow(|state| state.height)
}

struct Part<'a> {
    main: Source,
    files: &'a HashMap<FileId, InputFile>,
    missing: &'a OnceLock<String>,
    unix_seconds: i64,
    local_offset: i32,
}

impl Part<'_> {
    fn input(&self, id: FileId) -> FileResult<&InputFile> {
        if let Some(file) = self.files.get(&id) {
            return Ok(file);
        }
        // A package is supplied as a unit. Never resolve a missing file
        // inside one against the document folder.
        if let VirtualRoot::Package(spec) = id.root() {
            if id.vpath().get_without_slash() == "typst.toml" {
                self.missing.get_or_init(|| spec.to_string());
            }
        } else {
            self.missing
                .get_or_init(|| id.vpath().get_with_slash().to_owned());
        }
        Err(FileError::AccessDenied)
    }
}

impl World for Part<'_> {
    fn library(&self) -> &LazyHash<Library> {
        LIBRARY.with(|library| unsafe { &*(library as *const LazyHash<Library>) })
    }

    fn book(&self) -> &LazyHash<FontBook> {
        FONTS.with(|fonts| unsafe { &*(&fonts.0 as *const LazyHash<FontBook>) })
    }

    fn main(&self) -> FileId {
        self.main.id()
    }

    fn source(&self, id: FileId) -> FileResult<Source> {
        if id == self.main.id() {
            Ok(self.main.clone())
        } else {
            let file = self.input(id)?;
            file.source
                .get_or_init(|| Ok(Source::new(id, file.data.as_str()?.to_owned())))
                .clone()
        }
    }

    fn file(&self, id: FileId) -> FileResult<Bytes> {
        Ok(self.input(id)?.data.clone())
    }

    fn font(&self, index: usize) -> Option<Font> {
        FONTS.with(|fonts| fonts.1.get(index).cloned())
    }

    // The host supplies one snapshot for the whole preview, including
    // dependency retries. The guest has no clock or timezone imports.
    fn today(&self, offset: Option<Duration>) -> Option<Datetime> {
        let shift = offset.map_or(i64::from(self.local_offset), |d| d.seconds() as i64);
        let seconds = self.unix_seconds.checked_add(shift);
        let date = seconds.and_then(|s| time::OffsetDateTime::from_unix_timestamp(s).ok());
        let (Some(seconds), Some(date)) = (seconds, date) else {
            DATE_WINDOW.set((0, 0));
            return None;
        };
        let (from, until) = DATE_WINDOW.get();
        let midnight = self.unix_seconds.saturating_sub(seconds.rem_euclid(86400));
        DATE_WINDOW.set((
            from.max(midnight),
            until.min(midnight.saturating_add(86400)),
        ));
        let date = date.date();
        Some(Datetime::Date(date))
    }
}

fn draw(
    text: String,
    main: &str,
    files: &HashMap<FileId, InputFile>,
    missing: &OnceLock<String>,
    unix_seconds: i64,
    local_offset: i32,
) -> Result<(String, Abs, Abs), String> {
    let vpath = VirtualPath::new(main).map_err(|_| "bad path".to_string())?;
    let id = FileId::new(RootedPath::new(VirtualRoot::Project, vpath));
    let world = Part {
        main: Source::new(id, text),
        files,
        missing,
        unix_seconds,
        local_offset,
    };
    let document: PagedDocument = typst::compile(&world).output.map_err(|errors| {
        errors
            .first()
            .map(|error| error.message.to_string())
            .unwrap_or_else(|| "the source does not compile".to_string())
    })?;
    let Some(first) = document.pages().first() else {
        return Err("the source has no content".to_string());
    };
    let height = first.frame.height();
    let baseline = first_baseline(&first.frame, Abs::zero()).unwrap_or(Abs::zero());
    let options = Default::default();
    let svg = match document.pages().len() {
        1 => typst_svg::svg(first, &options),
        _ => typst_svg::svg_merged(&document, &options, Abs::zero()),
    };
    Ok((svg, baseline, height))
}

// Where text in a line beside the picture sits. A caller that needs the
// baseline of a whole line, such as one with a fraction, starts the line with
// a fully transparent marker; its baseline wins. Otherwise it is the y of the
// first text run, found depth first in drawing order.
fn first_baseline(frame: &Frame, top: Abs) -> Option<Abs> {
    find_text(frame, top, true).or_else(|| find_text(frame, top, false))
}

fn find_text(frame: &Frame, top: Abs, marker: bool) -> Option<Abs> {
    for (pos, item) in frame.items() {
        match item {
            FrameItem::Text(text) if !marker || transparent(&text.fill) => {
                return Some(top + pos.y)
            }
            FrameItem::Group(group) => {
                if let Some(y) = find_text(&group.frame, top + pos.y + group.transform.ty, marker) {
                    return Some(y);
                }
            }
            _ => {}
        }
    }
    None
}

fn transparent(paint: &Paint) -> bool {
    matches!(paint, Paint::Solid(color) if color.alpha() == Some(0.0))
}
