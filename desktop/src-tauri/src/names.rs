// SPDX-License-Identifier: AGPL-3.0-only
//! Windows-safe file names and paths.

use std::path::{Path, PathBuf};

const RESERVED: &[&str] = &[
    "CON", "PRN", "AUX", "NUL", "COM1", "COM2", "COM3", "COM4", "COM5", "COM6", "COM7", "COM8", "COM9", "LPT1", "LPT2", "LPT3", "LPT4", "LPT5", "LPT6", "LPT7", "LPT8", "LPT9",
];

/// Longest file name we create (bytes), well under the 255 limit.
pub const MAX_NAME_BYTES: usize = 150;
/// Longest full path we create; Windows' classic limit is 260 including the terminator.
pub const MAX_PATH_CHARS: usize = 240;

fn split_ext(name: &str) -> (&str, &str) {
    match name.rfind('.') {
        Some(i) if i > 0 => (&name[..i], &name[i..]),
        _ => (name, ""),
    }
}

fn truncate_bytes(s: &str, max: usize) -> &str {
    if s.len() <= max {
        return s;
    }
    let mut end = max;
    while !s.is_char_boundary(end) {
        end -= 1;
    }
    &s[..end]
}

/// Make a name safe to create on Windows (and elsewhere): no path separators or reserved characters,
/// no trailing dots/spaces, no reserved device names, bounded length. Never empty.
pub fn safe_file_name(name: &str) -> String {
    let base = name.rsplit(['/', '\\']).next().unwrap_or("");
    let cleaned: String = base.chars().map(|c| if c.is_control() || "<>:\"/\\|?*".contains(c) { '_' } else { c }).collect();
    let cleaned = cleaned.trim_matches(|c: char| c == ' ' || c == '.').to_string();
    if cleaned.is_empty() {
        return "download".into();
    }
    let (stem, ext) = split_ext(&cleaned);
    let ext_t = truncate_bytes(ext, 20);
    let stem_t = truncate_bytes(stem, MAX_NAME_BYTES.saturating_sub(ext_t.len()).max(1)).trim_end_matches([' ', '.']);
    let stem_t = if stem_t.is_empty() { "download" } else { stem_t };
    let reserved = RESERVED.contains(&stem_t.to_ascii_uppercase().as_str());
    if reserved {
        format!("_{stem_t}{ext_t}")
    } else {
        format!("{stem_t}{ext_t}")
    }
}

/// Shorten `name` so that `dir\name` stays within MAX_PATH_CHARS (keeping the extension).
pub fn fit_to_path(dir: &Path, name: &str) -> String {
    let room = MAX_PATH_CHARS.saturating_sub(dir.to_string_lossy().chars().count() + 1);
    if name.chars().count() <= room {
        return name.to_string();
    }
    let (stem, ext) = split_ext(name);
    let keep = room.saturating_sub(ext.chars().count()).max(1);
    let stem: String = stem.chars().take(keep).collect();
    format!("{}{}", stem.trim_end_matches([' ', '.']), ext)
}

/// `name`, or `name (2).ext`, `name (3).ext`... the first that does not exist.
pub fn unique_path(dir: &Path, name: &str, exists: impl Fn(&Path) -> bool) -> PathBuf {
    let name = fit_to_path(dir, &safe_file_name(name));
    let first = dir.join(&name);
    if !exists(&first) {
        return first;
    }
    let (stem, ext) = split_ext(&name);
    for n in 2..10_000 {
        let cand = fit_to_path(dir, &format!("{stem} ({n}){ext}"));
        let p = dir.join(cand);
        if !exists(&p) {
            return p;
        }
    }
    dir.join(format!("{stem} ({}){ext}", std::process::id()))
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::collections::HashSet;

    #[test]
    fn basic_cleaning() {
        assert_eq!(safe_file_name("plan.pdf"), "plan.pdf");
        assert_eq!(safe_file_name("a/b\\c:d*e?.txt"), "c_d_e_.txt");
        assert_eq!(safe_file_name("  report. "), "report");
        assert_eq!(safe_file_name(""), "download");
        assert_eq!(safe_file_name("..."), "download");
        assert_eq!(safe_file_name("tab\tname.txt"), "tab_name.txt");
        assert_eq!(safe_file_name("Zażółć gęślą.pdf"), "Zażółć gęślą.pdf");
    }

    #[test]
    fn reserved_names() {
        assert_eq!(safe_file_name("CON"), "_CON");
        assert_eq!(safe_file_name("nul.txt"), "_nul.txt");
        assert_eq!(safe_file_name("Com1.pdf"), "_Com1.pdf");
        assert_eq!(safe_file_name("LPT9"), "_LPT9");
        assert_eq!(safe_file_name("console.txt"), "console.txt");
        assert_eq!(safe_file_name("COM10.txt"), "COM10.txt");
    }

    #[test]
    fn long_names_keep_extension_and_char_boundaries() {
        let long = format!("{}.dwg", "é".repeat(300));
        let s = safe_file_name(&long);
        assert!(s.len() <= MAX_NAME_BYTES + 1, "{}", s.len());
        assert!(s.ends_with(".dwg"));
    }

    #[test]
    fn long_paths_are_shortened() {
        let dir = PathBuf::from(format!("C:\\Users\\me\\AppData\\Local\\EasyFTP\\edit\\{}", "x".repeat(150)));
        let n = fit_to_path(&dir, &format!("{}.pdf", "a".repeat(200)));
        assert!(dir.to_string_lossy().chars().count() + 1 + n.chars().count() <= MAX_PATH_CHARS);
        assert!(n.ends_with(".pdf"));
    }

    #[test]
    fn uniqueness() {
        let dir = Path::new("/d");
        let taken: HashSet<PathBuf> = ["/d/a.pdf", "/d/a (2).pdf"].iter().map(PathBuf::from).collect();
        let p = unique_path(dir, "a.pdf", |p| taken.contains(p));
        assert_eq!(p, PathBuf::from("/d/a (3).pdf"));
        assert_eq!(unique_path(dir, "b.pdf", |p| taken.contains(p)), PathBuf::from("/d/b.pdf"));
        assert_eq!(unique_path(dir, "NUL.txt", |_| false), PathBuf::from("/d/_NUL.txt"));
    }
}
