//! Cores do buscalogo.com, em claro e escuro, e fontes do sistema.

use crate::config::Appearance;
use egui::{Color32, ThemePreference};
use fastframe_ui::{BaseColors, Colors, LinkColors, Look, Theme};

const fn hex(rgb: u32) -> Color32 {
    Color32::from_rgb((rgb >> 16) as u8, (rgb >> 8) as u8, rgb as u8)
}

const AMBER: Color32 = hex(0xe8942a);
const INK: Color32 = hex(0x1b1b1f);

/// Verde e vermelho de texto, legíveis sobre o fundo.
pub struct Signals {
    pub good: Color32,
    pub bad: Color32,
    pub attention: Color32,
}

pub fn signals(dark: bool) -> Signals {
    if dark {
        Signals { good: hex(0x5dd39e), bad: hex(0xff8a80), attention: hex(0xf2b262) }
    } else {
        Signals { good: hex(0x0b7a4b), bad: hex(0xb3261e), attention: hex(0x8f5206) }
    }
}

fn colors(dark: bool) -> Colors {
    let neutral = BaseColors::neutral(dark);
    let base = if dark {
        BaseColors {
            window: hex(0x0c0c0e),
            panel: hex(0x18181b),
            surface: hex(0x26262a),
            surface_hover: hex(0x2f2f35),
            surface_active: hex(0x3a3a42),
            outline: hex(0x2f2f35),
            text: hex(0xf4f4f5),
            secondary: hex(0xa1a1aa),
            accent: AMBER,
            accent_hover: hex(0xf0a347),
            on_accent: INK,
            popover: hex(0x18181b),
            ..neutral
        }
    } else {
        BaseColors {
            window: hex(0xf7f7f8),
            panel: hex(0xffffff),
            surface: hex(0xececee),
            surface_hover: hex(0xe2e2e6),
            surface_active: hex(0xd3d3d9),
            outline: hex(0xdcdce0),
            text: INK,
            secondary: hex(0x5c5c66),
            accent: AMBER,
            accent_hover: hex(0xd4831f),
            on_accent: INK,
            popover: hex(0xffffff),
            ..neutral
        }
    };
    let mut colors = Colors::from_base("BuscaLogo", dark, &base);
    // O âmbar puro não tem contraste para texto no tema claro.
    let link = signals(dark).attention;
    colors.link = LinkColors { rest: link, hover: colors.foreground, active: colors.foreground };
    colors
}

/// Claro, escuro ou como o sistema estiver.
pub fn apply(ctx: &egui::Context, appearance: Appearance) {
    ctx.set_theme(match appearance {
        Appearance::Claro => ThemePreference::Light,
        Appearance::Escuro => ThemePreference::Dark,
        Appearance::Sistema => system(),
    });
}

#[cfg(target_os = "linux")]
fn system() -> ThemePreference {
    match fastframe_desktop::setting("org.gnome.desktop.interface", "color-scheme").as_deref() {
        Some("prefer-dark") => ThemePreference::Dark,
        Some(_) => ThemePreference::Light,
        None => ThemePreference::System,
    }
}

#[cfg(not(target_os = "linux"))]
fn system() -> ThemePreference {
    ThemePreference::System
}

/// Tema e fontes de uma janela nova.
pub fn setup(ctx: &egui::Context) {
    let mut fonts = fastframe_fonts::FontSetup::default().definitions();
    let rendering = fastframe_text::detect();
    rendering.apply_to(&mut fonts);
    ctx.set_fonts(fonts);
    let theme = Theme::new("BuscaLogo", colors(false), colors(true));
    fastframe_ui::set_look(ctx, Look::fastframe().with_theme(theme).egui_visuals(true));
    ctx.all_styles_mut(|style| rendering.apply_to_visuals(&mut style.visuals));
}
