//! Depois de uma atualização, trocar esta janela pelo programa novo.
//!
//! O pacote troca o arquivo no disco, mas o programa antigo continua na
//! memória. Quando o Agent volta em outra versão e o arquivo é mais novo, a
//! janela fecha e o mesmo processo passa a ser o programa novo.

use std::path::{Path, PathBuf};
use std::sync::{Mutex, PoisonError};
use std::time::SystemTime;

/// O que a janela nova precisa saber da antiga.
#[derive(Clone, Copy, Debug, Default, PartialEq, Eq)]
pub struct Resume {
    /// Só com o ícone perto do relógio.
    pub hidden: bool,
    /// O Agent foi aberto pela janela antiga, e "Sair" ainda o para.
    pub ours: bool,
}

pub const RESUME: &str = "--retomar";

impl Resume {
    pub fn argument(self) -> &'static str {
        match (self.hidden, self.ours) {
            (false, false) => "janela",
            (true, false) => "icone",
            (false, true) => "janela-e-agent",
            (true, true) => "icone-e-agent",
        }
    }

    pub fn parse(text: &str) -> Option<Self> {
        [(false, false), (true, false), (false, true), (true, true)]
            .map(|(hidden, ours)| Self { hidden, ours })
            .into_iter()
            .find(|r| r.argument() == text)
    }
}

/// O arquivo deste programa, como estava quando ele abriu.
#[derive(Debug)]
pub struct Relaunch {
    path: PathBuf,
    modified: SystemTime,
    next: Mutex<Option<Resume>>,
}

impl Relaunch {
    /// No Windows o arquivo de um programa aberto não é trocado: o instalador
    /// pede para fechá-lo.
    pub fn here() -> Option<Self> {
        if !cfg!(unix) {
            return None;
        }
        // Tem de ser na partida: depois da troca, o sistema diz "(deleted)".
        Self::of(&std::env::current_exe().ok()?)
    }

    pub fn of(path: &Path) -> Option<Self> {
        Some(Self { path: path.to_owned(), modified: modified(path)?, next: Mutex::default() })
    }

    /// O arquivo foi trocado por um mais novo?
    pub fn newer(&self) -> bool {
        modified(&self.path).is_some_and(|now| now > self.modified)
    }

    fn next(&self) -> std::sync::MutexGuard<'_, Option<Resume>> {
        self.next.lock().unwrap_or_else(PoisonError::into_inner)
    }

    pub fn ask(&self, resume: Resume) {
        *self.next() = Some(resume);
    }

    pub fn asked(&self) -> bool {
        self.next().is_some()
    }

    pub fn take(&self) -> Option<Resume> {
        self.next().take()
    }

    /// Vira o programa novo. Só volta se não conseguir.
    #[cfg(unix)]
    pub fn run(&self, base: &str, resume: Resume) -> std::io::Error {
        use std::os::unix::process::CommandExt;
        if let Err(e) = self.check() {
            return e;
        }
        std::process::Command::new(&self.path).args(["--api", base, RESUME, resume.argument()]).exec()
    }

    /// Depois do `exec` não há volta: antes, o programa novo tem de ser esta
    /// janela (o pacote pode trazer a Neutralino) e abrir neste computador.
    #[cfg(unix)]
    fn check(&self) -> std::io::Result<()> {
        use std::io::Error;
        use std::process::{Command, Stdio};
        let program = std::fs::read(&self.path)?;
        if !program.windows(RESUME.len()).any(|w| w == RESUME.as_bytes()) {
            return Err(Error::other("é outro programa"));
        }
        let status = Command::new(&self.path).arg("--ajuda").stdout(Stdio::null()).status()?;
        if status.success() { Ok(()) } else { Err(Error::other(status.to_string())) }
    }
}

fn modified(path: &Path) -> Option<SystemTime> {
    path.metadata().ok().filter(|m| m.is_file())?.modified().ok()
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::time::Duration;

    #[test]
    fn so_um_arquivo_mais_novo_conta() {
        let path = std::env::temp_dir().join(format!("bl-troca-{}", std::process::id()));
        let put = |when: SystemTime| {
            // Como o dpkg: outro arquivo, movido para o lugar.
            let new = path.with_extension("novo");
            std::fs::write(&new, "x").unwrap();
            std::fs::File::options().write(true).open(&new).unwrap().set_modified(when).unwrap();
            std::fs::rename(&new, &path).unwrap();
        };
        let now = SystemTime::now();
        put(now);
        let r = Relaunch::of(&path).unwrap();
        assert!(!r.newer());
        put(now - Duration::from_secs(60));
        assert!(!r.newer(), "uma versão mais antiga");
        put(now + Duration::from_secs(60));
        assert!(r.newer());
        std::fs::remove_file(&path).unwrap();
        assert!(!r.newer(), "no meio da troca");
    }

    #[test]
    fn argumento_vai_e_volta() {
        for hidden in [false, true] {
            for ours in [false, true] {
                let r = Resume { hidden, ours };
                assert_eq!(Resume::parse(r.argument()), Some(r));
            }
        }
        assert_eq!(Resume::parse("outra"), None);
    }
}
