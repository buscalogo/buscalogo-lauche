//! O BuscaLogo abre sozinho quando a pessoa entra no computador?
//!
//! O Agent responde só pelo arquivo que ele grava na pasta da pessoa. O pacote
//! `.deb` põe outro, para todos, em `/etc/xdg/autostart`; o ambiente gráfico usa
//! os dois, e o da pessoa vale no lugar do de mesmo nome. Aqui só se lê.

use std::path::{Path, PathBuf};

const ENTRY: &str = "buscalogo-agent.desktop";

/// As pastas que o ambiente gráfico consulta, a da pessoa primeiro.
#[derive(Clone, Debug)]
pub struct Folders(Vec<PathBuf>);

impl Folders {
    /// `None` fora do Linux: lá vale a resposta do Agent.
    pub fn here() -> Option<Self> {
        if !cfg!(target_os = "linux") {
            return None;
        }
        let absolute = |p: PathBuf| p.is_absolute().then_some(p);
        let variable = |name| std::env::var_os(name).map(PathBuf::from).and_then(absolute);
        let own = variable("XDG_CONFIG_HOME").or_else(|| Some(std::env::home_dir()?.join(".config")))?;
        let system = std::env::var_os("XDG_CONFIG_DIRS").unwrap_or_default();
        let mut system: Vec<PathBuf> = std::env::split_paths(&system).filter_map(absolute).collect();
        if system.is_empty() {
            system.push("/etc/xdg".into());
        }
        Some(Self::new(std::iter::once(own).chain(system)))
    }

    pub fn new(config: impl IntoIterator<Item = PathBuf>) -> Self {
        Self(config.into_iter().map(|c| c.join("autostart")).collect())
    }

    /// Vale o primeiro arquivo encontrado, mesmo que ele desligue.
    pub fn on(&self) -> bool {
        self.0.iter().map(|f| f.join(ENTRY)).find(|p| p.exists()).is_some_and(|p| starts(&p))
    }
}

fn starts(path: &Path) -> bool {
    let text = std::fs::read_to_string(path).unwrap_or_default();
    let mut main = false;
    for line in text.lines().map(str::trim) {
        if line.starts_with('[') {
            main = line == "[Desktop Entry]";
        } else if let Some((key, value)) = line.split_once('=').filter(|_| main) {
            match (key.trim_end(), value.trim_start()) {
                ("Hidden", "true") | ("X-GNOME-Autostart-enabled", "false") => return false,
                _ => {}
            }
        }
    }
    !text.is_empty()
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn o_arquivo_da_pessoa_vale_no_lugar_do_pacote() {
        let root = std::env::temp_dir().join(format!("bl-inicio-{}", std::process::id()));
        let (own, system) = (root.join("pessoa"), root.join("todos"));
        let folders = Folders::new([own.clone(), system.clone()]);
        let put = |config: &Path, extra: &str| {
            std::fs::create_dir_all(config.join("autostart")).unwrap();
            let text = format!("[Desktop Entry]\nType=Application\nExec=/x\n{extra}");
            std::fs::write(config.join("autostart").join(ENTRY), text).unwrap();
        };
        assert!(!folders.on());
        put(&system, "");
        assert!(folders.on(), "o do pacote basta");
        put(&own, "Hidden=true\n");
        assert!(!folders.on());
        put(&own, "X-GNOME-Autostart-enabled=false\n");
        assert!(!folders.on());
        put(&own, "\n[Desktop Action x]\nHidden=true\n");
        assert!(folders.on(), "outra seção não conta");
        std::fs::remove_dir_all(root).unwrap();
    }
}
