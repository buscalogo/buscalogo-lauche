//! Avisa o `launch.sh` do pacote `.deb` que a janela abriu.
//!
//! Ele inicia o Agent sem a janela quando ela não consegue abrir, e o código de
//! saída não basta: no fim da sessão a biblioteca do X11 encerra o programa com
//! o mesmo 1 de uma falha na partida.

use std::path::PathBuf;
use std::sync::atomic::{AtomicBool, Ordering};

/// O arquivo que existe enquanto a janela ainda não apareceu.
pub const OPENING_ENV: &str = "BUSCALOGO_ABRINDO";

static OPENING: AtomicBool = AtomicBool::new(false);

fn mark() -> Option<PathBuf> {
    std::env::var_os(OPENING_ENV).filter(|v| !v.is_empty()).map(PathBuf::from)
}

/// Uma janela vai abrir: a primeira, a que volta da bandeja ou a do programa novo.
pub fn started() {
    let Some(mark) = mark() else { return };
    OPENING.store(true, Ordering::Relaxed);
    if let Err(e) = std::fs::write(&mark, "") {
        eprintln!("{}: {e}", mark.display());
    }
}

/// A janela já desenhou. Pode ser chamada a cada quadro.
pub fn finished() {
    if !OPENING.swap(false, Ordering::Relaxed) {
        return;
    }
    if let Some(Err(e)) = mark().map(std::fs::remove_file) {
        eprintln!("{OPENING_ENV}: {e}");
    }
}
