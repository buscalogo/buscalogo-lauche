//! Ícone do app e bandeja do sistema.

use std::sync::OnceLock;

use fastframe_shell::Waker;
use fastframe_tray::{Config, MenuItem, Tray};

use crate::identity::{APP_NAME, APP_SLUG};

pub use fastframe_tray::Event as TrayEvent;

const MASCOT: &[u8] = include_bytes!("../assets/mascote.png");

/// A bandeja. Sem uma (nos testes ou em um ambiente sem suporte), fechar a
/// janela encerra o app.
#[derive(Default)]
pub struct Desktop {
    tray: Option<Tray>,
    /// Situação mostrada no menu.
    shown: String,
    quit_label: &'static str,
}

impl Desktop {
    pub fn new(waker: &Waker) -> Self {
        let config = Config {
            id: APP_SLUG,
            title: APP_NAME.into(),
            icon,
            template_icon: None,
            themed_icon: false,
            menu: vec![
                MenuItem::action("situacao", "Verificando…").enabled(false),
                MenuItem::Separator,
                MenuItem::action("mostrar", "Mostrar janela"),
                MenuItem::action("esconder", "Esconder janela"),
                MenuItem::Separator,
                MenuItem::action("sair", "Sair"),
            ],
        };
        let waker = waker.clone();
        Self { tray: Tray::spawn(config, move || waker.wake()), shown: String::new(), quit_label: "" }
    }

    /// Há bandeja visível? Sem ela não haveria como reabrir a janela.
    pub fn has_tray(&self) -> bool {
        self.tray.as_ref().is_some_and(Tray::is_shown)
    }

    pub fn events(&self) -> Vec<TrayEvent> {
        self.tray.as_ref().map(Tray::events).unwrap_or_default()
    }

    /// Diz o que "Sair" faz com o Agent. `None`: ele não está em execução.
    pub fn set_stops_agent(&mut self, stops: Option<bool>) {
        let label = match stops {
            Some(true) => "Sair e parar o Agent",
            Some(false) => "Sair só da janela (o Agent continua funcionando)",
            None => "Sair",
        };
        if let Some(tray) = &mut self.tray
            && self.quit_label != label
        {
            tray.set_label("sair", label);
            self.quit_label = label;
        }
    }

    /// Mostra a situação da rede no menu e na dica do ícone.
    pub fn set_status(&mut self, text: &str) {
        if let Some(tray) = &mut self.tray
            && self.shown != text
        {
            tray.set_label("situacao", text);
            tray.set_tooltip(format!("{APP_NAME}\n{text}"));
            text.clone_into(&mut self.shown);
        }
    }
}

/// O mascote centralizado em um quadrado transparente de `size` × `size`.
pub fn icon(size: usize) -> Vec<u8> {
    let side = u32::try_from(size).unwrap_or(64);
    let mascot = mascot(side);
    let mut canvas = image::RgbaImage::new(side, side);
    let left = side.saturating_sub(mascot.width()) / 2;
    image::imageops::replace(&mut canvas, &mascot, i64::from(left), 0);
    canvas.into_raw()
}

/// O mascote com a altura pedida, na proporção original.
pub fn mascot(height: u32) -> image::RgbaImage {
    static SOURCE: OnceLock<image::DynamicImage> = OnceLock::new();
    let source = SOURCE.get_or_init(|| image::load_from_memory(MASCOT).unwrap_or_default());
    source.resize(height, height, image::imageops::FilterType::CatmullRom).into_rgba8()
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn icone_abre_e_tem_o_tamanho_pedido() {
        for size in [16, 32, 128] {
            let pixels = icon(size);
            assert_eq!(pixels.len(), size * size * 4);
            assert!(pixels.iter().any(|p| *p != 0));
        }
    }
}
