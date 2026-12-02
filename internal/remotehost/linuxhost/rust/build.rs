use std::env;

fn main() {
    println!("cargo:rerun-if-changed=build.rs");
    // Zero-hard-dependency runtime dlopen architecture: no Linux system C
    // headers or -dev packages are required at compile time. Optional C shims
    // are strictly gated behind the `c-shims` Cargo feature on Linux targets.
    if env::var("CARGO_CFG_TARGET_OS").as_deref() == Ok("linux") {
        println!("cargo:rustc-link-lib=dl");
    }
}
