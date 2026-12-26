//! Barra lateral: a marca, as telas do app e a saída para o painel completo.

use egui::{Align2, Color32, Rect, Role, Sense, TextureHandle, Ui, Vec2, WidgetInfo, pos2, vec2};
use fastframe_ui::{Icon, TextRole, tokens};

use super::Section;
use super::widgets::text_line;

pub const WIDTH: f32 = 208.0;
const ROW: f32 = 40.0;
const BRAND: f32 = 62.0;

pub enum Clicked {
    Section(Section),
    /// Abrir o painel HTML no navegador.
    Panel,
}

/// As telas, na ordem da barra e dos atalhos. O BuscaLogo DNS não tem conta nem
/// publica sites.
pub fn sections(light: bool) -> impl Iterator<Item = (&'static str, Icon, Section)> {
    [
        ("Início", Icon::House, Section::Home),
        ("Meus domínios", Icon::Globe, Section::Domains),
        ("Minha conta", Icon::User, Section::Account),
        ("Situação", Icon::Info, Section::Situation),
        ("Ajustes", Icon::Settings, Section::Settings),
    ]
    .into_iter()
    .filter(move |(.., section)| !light || !matches!(section, Section::Domains | Section::Account))
}

/// `online`: sem o Agent, o painel completo também não abre.
pub fn show(
    ui: &mut Ui,
    current: Section,
    mascot: &TextureHandle,
    online: bool,
    light: bool,
) -> Option<Clicked> {
    let area = ui.max_rect().shrink2(vec2(12.0, 14.0));
    brand(ui, area, mascot);
    let row = |y: f32| Rect::from_min_size(pos2(area.left(), y), vec2(area.width(), ROW));
    let top = area.top() + BRAND;
    let mut clicked = None;
    for (i, (label, icon, section)) in sections(light).enumerate() {
        if item(ui, row(top + i as f32 * (ROW + 4.0)), label, icon, section == current, true) {
            clicked = Some(Clicked::Section(section));
        }
    }
    if item(ui, row(area.bottom() - ROW), "Painel completo", Icon::ExternalLink, false, online) {
        clicked = Some(Clicked::Panel);
    }
    clicked
}

fn brand(ui: &Ui, area: Rect, mascot: &TextureHandle) {
    let colors = tokens(ui.ctx()).colors.clone();
    let size = mascot.resolution_vec2() * (34.0 / mascot.resolution_vec2().y);
    let image = Rect::from_min_size(area.min + vec2(4.0, 2.0), size);
    egui::Image::new((mascot.id(), size)).paint_at(ui, image);
    let font = TextRole::Title3.font_id(ui.ctx());
    let at = pos2(image.right() + 10.0, image.center().y);
    let amber = super::theme::signals(ui.visuals().dark_mode).attention;
    let text = |at, text: &str, color| ui.painter().text(at, Align2::LEFT_CENTER, text, font.clone(), color);
    let first = text(at, "Busca", colors.foreground);
    text(pos2(first.right(), at.y), "Logo", amber);
}

fn item(ui: &mut Ui, rect: Rect, label: &str, icon: Icon, selected: bool, enabled: bool) -> bool {
    let colors = tokens(ui.ctx()).colors.clone();
    let sense = if enabled { Sense::click() } else { Sense::hover() };
    let response = ui.interact(rect, ui.scope_id().with(label), sense);
    response.widget_info(|| WidgetInfo::selected(Role::Button, enabled, selected, label));
    let hot = enabled && (response.hovered() || response.has_focus());
    let fill = match (selected, hot) {
        (true, _) => colors.primary.background.gamma_multiply(0.22),
        (false, true) => colors.accent,
        (false, false) => Color32::TRANSPARENT,
    };
    ui.painter().rect_filled(rect, 10.0, fill);
    if response.has_focus() {
        let ring = egui::Stroke::new(2.0, colors.ring);
        ui.painter().rect_stroke(rect, 10.0, ring, egui::StrokeKind::Inside);
    }
    let mut color = if selected || hot { colors.foreground } else { colors.muted_foreground };
    if !enabled {
        color = color.gamma_multiply(0.5);
    }
    let at = Rect::from_center_size(rect.left_center() + vec2(22.0, 0.0), Vec2::splat(18.0));
    icon.paint(ui.painter(), at, color);
    let role = if selected { TextRole::Headline } else { TextRole::Body };
    let at = rect.left_center() + vec2(42.0, 0.0);
    text_line(ui, at, Align2::LEFT_CENTER, rect.width() - 48.0, label, role, color);
    if !enabled {
        response.on_hover_text("Disponível quando o BuscaLogo estiver em execução");
        return false;
    }
    response.on_hover_cursor(egui::CursorIcon::PointingHand).clicked()
}
