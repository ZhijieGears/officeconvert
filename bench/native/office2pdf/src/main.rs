// The native measurement of office2pdf 0.12.1 for the part 转 PDF (devkit README, bench/native.yaml): the cases of
// tests/cases/to-pdf.json that bench/cases selects for the part, converted with convert_bytes; it prints the
// lines gearbench reads (value, mem, cases).
use std::alloc::{GlobalAlloc, Layout, System};
use std::sync::atomic::{AtomicU64, AtomicI64, Ordering};
use std::time::Instant;

use base64::Engine;
use office2pdf::config::{ConvertOptions, Format};

struct Counting;
static ALLOCATED: AtomicU64 = AtomicU64::new(0);
static LIVE: AtomicI64 = AtomicI64::new(0);

// SAFETY: forwards to the system allocator and only counts.
unsafe impl GlobalAlloc for Counting {
    unsafe fn alloc(&self, l: Layout) -> *mut u8 {
        ALLOCATED.fetch_add(l.size() as u64, Ordering::Relaxed);
        LIVE.fetch_add(l.size() as i64, Ordering::Relaxed);
        // SAFETY: the caller's layout goes on unchanged.
        unsafe { System.alloc(l) }
    }
    unsafe fn dealloc(&self, p: *mut u8, l: Layout) {
        LIVE.fetch_sub(l.size() as i64, Ordering::Relaxed);
        // SAFETY: p came from System.alloc with this layout.
        unsafe { System.dealloc(p, l) }
    }
}

#[global_allocator]
static GLOBAL: Counting = Counting;

fn cpu_ns() -> u64 {
    let mut t = libc::timespec { tv_sec: 0, tv_nsec: 0 };
    // SAFETY: t is a valid timespec for clock_gettime to fill.
    unsafe { libc::clock_gettime(libc::CLOCK_PROCESS_CPUTIME_ID, &mut t) };
    t.tv_sec as u64 * 1_000_000_000 + t.tv_nsec as u64
}

struct Case {
    data: Vec<u8>,
    format: Format,
    pages: i64,
}

fn cases() -> Vec<Case> {
    let raw = std::fs::read("../../../tests/cases/to-pdf.json").expect("tests/cases/to-pdf.json");
    let v: serde_json::Value = serde_json::from_slice(&raw).expect("JSON");
    let mut out = Vec::new();
    for c in v["cases"].as_array().expect("cases") {
        let problems = c["problems"].as_array().map(|p| p.is_empty()).unwrap_or(false);
        let format = match c["from"].as_str() {
            Some("docx") => Format::Docx,
            Some("xlsx") => Format::Xlsx,
            Some("pptx") => Format::Pptx,
            _ => continue,
        };
        if !problems || c.get("password").is_some() {
            continue;
        }
        let data = base64::engine::general_purpose::STANDARD.decode(c["input"].as_str().expect("input")).expect("base64");
        out.push(Case { data, format, pages: c["pages"].as_i64().expect("pages") });
    }
    out
}

fn convert(c: &Case) -> Option<Vec<u8>> {
    office2pdf::convert_bytes(&c.data, c.format, &ConvertOptions::default()).ok().map(|r| r.pdf)
}

fn main() {
    let count: usize = std::env::var("GEARBENCH_COUNT").ok().and_then(|s| s.parse().ok()).unwrap_or(5);
    let base = LIVE.load(Ordering::Relaxed);
    let cs = cases();
    let passed = cs
        .iter()
        .filter(|c| convert(c).and_then(|pdf| lopdf::Document::load_mem(&pdf).ok()).map(|d| d.get_pages().len() as i64) == Some(c.pages))
        .count();
    println!("cases {}/{}", passed, cs.len());
    for _ in 0..count {
        let (a0, c0, t0) = (ALLOCATED.load(Ordering::Relaxed), cpu_ns(), Instant::now());
        for c in &cs {
            std::hint::black_box(convert(c));
        }
        let n = cs.len() as u64;
        let ns = t0.elapsed().as_nanos() as u64 / n;
        println!("value {} {} {}", ns, (cpu_ns() - c0) / n, (ALLOCATED.load(Ordering::Relaxed) - a0) / n);
    }
    if std::env::var("GEARBENCH_MEM").as_deref() == Ok("1") {
        drop(cs);
        println!("mem {}", LIVE.load(Ordering::Relaxed) - base);
    }
}
