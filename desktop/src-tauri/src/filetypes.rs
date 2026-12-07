// SPDX-License-Identifier: AGPL-3.0-only
//! Which files "Open in desktop app" will open (spec 5.3): documents, drawings, images and text only.

#[derive(Debug, PartialEq, Eq)]
pub enum TypeCheck {
    Allowed,
    Refused(String),
}

const ALLOWED: &[&str] = &[
    "pdf", "dwg", "dxf", "dwf", "rvt", "ifc", "docx", "xlsx", "pptx", "doc", "xls", "ppt", "rtf", "odt", "ods", "txt", "csv", "jpg", "jpeg", "png", "tif", "tiff", "heic",
];

/// Executables, installers, scripts, shortcuts, macro-enabled Office files, AutoLISP.
const DENIED: &[&str] = &[
    "exe", "msi", "msp", "com", "scr", "bat", "cmd", "ps1", "psm1", "vbs", "vbe", "js", "jse", "wsf", "wsh", "hta", "lnk", "url", "pif", "cpl", "reg", "msc", "jar", "dll", "sys", "appx", "msix", "appinstaller",
    "application", "gadget", "docm", "xlsm", "pptm", "dotm", "xltm", "potm", "ppam", "xlam", "sldm", "lsp", "fas", "vlx", "mnl", "arx", "scr", "sh", "py", "rb", "pl", "iso", "img",
];

pub fn extension(name: &str) -> Option<String> {
    let i = name.rfind('.')?;
    if i == 0 || i + 1 == name.len() {
        return None;
    }
    Some(name[i + 1..].to_ascii_lowercase())
}

pub fn check_type(name: &str) -> TypeCheck {
    let Some(ext) = extension(name) else {
        return TypeCheck::Refused("Files without a file extension can't be opened in a desktop program from here.".into());
    };
    if DENIED.contains(&ext.as_str()) {
        let why = match ext.as_str() {
            "docm" | "xlsm" | "pptm" | "dotm" | "xltm" | "potm" | "ppam" | "xlam" | "sldm" => "Office files with macros",
            "lsp" | "fas" | "vlx" | "mnl" | "arx" => "AutoLISP files",
            _ => "Programs, installers and scripts",
        };
        return TypeCheck::Refused(format!("{why} (.{ext}) are not opened from the portal for your safety. Download the file and check it first."));
    }
    if ALLOWED.contains(&ext.as_str()) {
        TypeCheck::Allowed
    } else {
        TypeCheck::Refused(format!("Files of type .{ext} can't be opened in a desktop program from here. Download the file instead."))
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn allowed() {
        for n in ["a.pdf", "A.DWG", "x.y.docx", "plan.Heic", "t.csv", "z.tiff"] {
            assert_eq!(check_type(n), TypeCheck::Allowed, "{n}");
        }
    }

    #[test]
    fn refused() {
        for n in ["setup.exe", "a.docm", "b.XLSM", "c.pptm", "d.lsp", "e.fas", "f.vlx", "g.ps1", "h.lnk", "noext", ".hidden", "trailingdot.", "a.zip", "a.pdf.exe", "x.bat", "y.js"] {
            assert!(matches!(check_type(n), TypeCheck::Refused(_)), "{n}");
        }
    }

    #[test]
    fn messages_are_plain() {
        match check_type("m.xlsm") {
            TypeCheck::Refused(m) => assert!(m.contains("macros")),
            _ => panic!(),
        }
        assert_eq!(extension("a.B"), Some("b".into()));
        assert_eq!(extension("noext"), None);
    }
}
