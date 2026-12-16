//! Find Typst's bundled fonts, so src/lib.rs builds in only the few fonts
//! that Crude's pictures use, not all of them.

use std::path::Path;
use std::process::Command;

fn main() {
    let cargo = std::env::var("CARGO").expect("CARGO");
    let output = Command::new(cargo)
        .args(["metadata", "--format-version=1", "--locked", "--offline", "--filter-platform"])
        .arg(std::env::var("TARGET").expect("TARGET"))
        .current_dir(std::env::var("CARGO_MANIFEST_DIR").expect("CARGO_MANIFEST_DIR"))
        .output()
        .expect("cargo metadata");
    assert!(output.status.success(), "cargo metadata failed");
    let text = String::from_utf8(output.stdout).expect("UTF-8 metadata");
    // Find the manifest of typst-assets in the metadata without a JSON
    // parser: its path is the one that ends in typst-assets-<version>.
    let key = "\"manifest_path\":\"";
    let manifest = text
        .split(key)
        .skip(1)
        .filter_map(|rest| rest.split('"').next())
        .find(|path| {
            Path::new(path)
                .parent()
                .and_then(|dir| dir.file_name())
                .is_some_and(|name| name.to_string_lossy().starts_with("typst-assets-"))
        })
        .expect("typst-assets in the metadata");
    let fonts = Path::new(manifest).parent().unwrap().join("files/fonts");
    println!("cargo:rustc-env=TYPST_FONTS={}", fonts.display());
    println!("cargo:rerun-if-changed=build.rs");
    println!("cargo:rerun-if-changed=Cargo.lock");
}
