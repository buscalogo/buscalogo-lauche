//! Preferências deste app, sem nada sensível.
//!
//! Ficam em uma pasta própria: os arquivos do Agent não são lidos nem
//! alterados por aqui.

use std::path::PathBuf;
use std::time::Duration;

use serde::{Deserialize, Serialize};

use crate::identity::APP_SLUG;

/// Tamanho, posição e estado da janela, em pontos.
#[derive(Clone, Copy, Debug, Default, PartialEq, Serialize, Deserialize)]
#[serde(default)]
pub struct WindowState {
    pub size: Option<[f32; 2]>,
    pub position: Option<[f32; 2]>,
    pub maximized: bool,
}

#[derive(Clone, Copy, Debug, Default, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "lowercase")]
pub enum Appearance {
    /// A mesma do sistema.
    #[default]
    Sistema,
    Claro,
    Escuro,
}

#[derive(Clone, Debug, PartialEq, Serialize, Deserialize)]
#[serde(default)]
pub struct Config {
    pub appearance: Appearance,
    /// Ao fechar a janela, continuar na bandeja.
    pub close_to_tray: bool,
    /// Chave pública da conta cuja cópia de segurança a pessoa disse ter
    /// guardado.
    pub backup_kept: String,
    pub window: WindowState,
}

impl Default for Config {
    fn default() -> Self {
        Self {
            appearance: Appearance::Sistema,
            close_to_tray: true,
            backup_kept: String::new(),
            window: WindowState::default(),
        }
    }
}

/// Lê e grava as preferências. A gravação acontece em outra thread.
pub struct Store {
    path: Option<PathBuf>,
    writer: fastframe_file::Writer,
}

impl Store {
    /// `~/.config/buscalogo-agent-ui/config.json`, ou o equivalente do sistema.
    pub fn open() -> Self {
        let dirs = fastframe_dirs::Dirs::platform("", "", APP_SLUG);
        Self::at(dirs.map(|d| d.config.join("config.json")))
    }

    /// Sem caminho, nada é gravado.
    pub fn at(path: Option<PathBuf>) -> Self {
        Self { path, writer: fastframe_file::Writer::new() }
    }

    /// Um arquivo ausente ou estragado vale como o padrão.
    pub fn load(&self) -> Config {
        let text = self.path.as_ref().and_then(|p| std::fs::read(p).ok());
        text.and_then(|t| serde_json::from_slice(&t).ok()).unwrap_or_default()
    }

    pub fn save(&self, config: &Config) {
        if let (Some(path), Ok(json)) = (&self.path, serde_json::to_vec(config)) {
            self.writer.write(path, json, fastframe_file::Access::Private);
        }
    }

    /// Espera a última gravação terminar (ao sair).
    pub fn flush(&self) {
        self.writer.flush(Duration::from_secs(2));
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn preferencias_voltam_iguais_e_arquivo_estragado_vira_padrao() {
        let folder = std::env::temp_dir().join(format!("buscalogo-ui-{}", std::process::id()));
        let path = folder.join("config.json");
        let store = Store::at(Some(path.clone()));
        assert_eq!(store.load(), Config::default());
        let config = Config { close_to_tray: false, ..Config::default() };
        store.save(&config);
        store.flush();
        assert_eq!(store.load(), config);
        std::fs::write(&path, "{").unwrap();
        assert_eq!(store.load(), Config::default());
        std::fs::remove_dir_all(folder).unwrap();
    }
}
