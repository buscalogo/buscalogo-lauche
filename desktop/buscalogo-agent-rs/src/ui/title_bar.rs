//! Barra de título própria: fina, na cor do app, com os botões da janela no
//! lado e na ordem configurados no sistema.

use egui::{
    Align2, Color32, CornerRadius, Rect, Role, Sense, Stroke, Ui, Vec2, ViewportCommand, WidgetInfo, pos2,
    vec2,
};
use fastframe_titlebar::Button;
use fastframe_ui::{TextRole, tokens};

use super::widgets::text_line;
use crate::identity::APP_NAME;

const HEIGHT: f32 = 36.0;
/// Raio dos cantos da janela. No Windows quem os arredonda é o sistema.
const CORNER: u8 = if cfg!(windows) { 0 } else { 12 };
const BUTTON: f32 = 20.0;
const STEP: f32 = 28.0;
const EDGE: f32 = 10.0;

/// Cantos da janela: retos quando maximizada ou com a barra do sistema.
pub fn corner(ctx: &egui::Context) -> u8 {
    let maximized = ctx.input(|i| i.viewport().maximized.unwrap_or(false));
    if maximized || !fastframe_titlebar::visible(ctx) { 0 } else { CORNER }
}

/// Desenha a barra no alto da janela.
pub fn show(ui: &mut Ui) {
    if !fastframe_titlebar::visible(ui.ctx()) {
        return;
    }
    let colors = tokens(ui.ctx()).colors.clone();
    let radius = corner(ui.ctx());
    let frame = egui::Frame::new().fill(colors.bars.title).corner_radius(CornerRadius {
        nw: radius,
        ne: radius,
        sw: 0,
        se: 0,
    });
    let panel =
        egui::Panel::top("barra-de-titulo").exact_size(HEIGHT).resizable(false).show_separator_line(false);
    panel.frame(frame).show(ui, bar);
}

fn bar(ui: &mut Ui) {
    let rect = ui.max_rect();
    // Antes dos botões, para eles ficarem com os próprios cliques.
    fastframe_titlebar::drag(ui, rect);
    let layout = fastframe_titlebar::layout();
    let focused = ui.input(|i| i.viewport().focused.unwrap_or(true));

    let mut left = rect.left() + EDGE;
    for button in &layout.left {
        window_button(ui, *button, pos2(left + STEP / 2.0, rect.center().y), focused);
        left += STEP;
    }
    let mut right = rect.right() - EDGE;
    for button in layout.right.iter().rev() {
        window_button(ui, *button, pos2(right - STEP / 2.0, rect.center().y), focused);
        right -= STEP;
    }

    let colors = tokens(ui.ctx()).colors.clone();
    let color = if focused { colors.foreground } else { colors.muted_foreground };
    let side = (left - rect.left()).max(rect.right() - right) + 12.0;
    let width = rect.width() - 2.0 * side;
    text_line(ui, rect.center(), Align2::CENTER_CENTER, width, APP_NAME, TextRole::Subheadline, color);
}

/// Botão redondo e discreto; o de fechar ganha destaque sob o ponteiro.
fn window_button(ui: &mut Ui, button: Button, center: egui::Pos2, focused: bool) {
    let maximized = ui.input(|i| i.viewport().maximized.unwrap_or(false));
    let (name, command) = match button {
        Button::Close => ("Fechar", ViewportCommand::Close),
        Button::Minimize => ("Minimizar", ViewportCommand::Minimized(true)),
        Button::Maximize if maximized => ("Restaurar", ViewportCommand::Maximized(false)),
        Button::Maximize => ("Maximizar", ViewportCommand::Maximized(true)),
    };
    // A área do clique é maior que o desenho.
    let area = Rect::from_center_size(center, vec2(STEP, HEIGHT));
    let response = ui.interact(area, ui.scope_id().with(name), Sense::CLICK);
    response.widget_info(|| WidgetInfo::labeled(Role::Button, true, name));

    let colors = tokens(ui.ctx()).colors.clone();
    let hot = response.hovered();
    let base = colors.foreground;
    let (fill, ink) = match (hot, button) {
        (true, Button::Close) => (colors.danger.background, Color32::WHITE),
        (true, _) => (base.gamma_multiply(0.2), base),
        (false, _) if focused => (base.gamma_multiply(0.1), base.gamma_multiply(0.85)),
        (false, _) => (base.gamma_multiply(0.05), base.gamma_multiply(0.45)),
    };
    let p = ui.painter();
    p.circle_filled(center, BUTTON / 2.0, fill);
    let stroke = Stroke::new(1.3, ink);
    let square = |c: egui::Pos2, half: f32| {
        p.rect_stroke(
            Rect::from_center_size(c, Vec2::splat(half * 2.0)),
            1.5,
            stroke,
            egui::StrokeKind::Middle,
        );
    };
    match button {
        Button::Close => {
            let d = 3.4;
            p.line_segment([center - vec2(d, d), center + vec2(d, d)], stroke);
            p.line_segment([center + vec2(-d, d), center + vec2(d, -d)], stroke);
        }
        Button::Minimize => {
            p.line_segment([center - vec2(4.0, 0.0), center + vec2(4.0, 0.0)], stroke);
        }
        Button::Maximize if maximized => {
            square(center + vec2(-1.0, 1.0), 2.8);
            p.line_segment([center + vec2(-1.6, -3.9), center + vec2(3.9, -3.9)], stroke);
            p.line_segment([center + vec2(3.9, -3.9), center + vec2(3.9, 1.6)], stroke);
        }
        Button::Maximize => square(center, 3.6),
    }
    if response.on_hover_text(name).clicked() {
        ui.ctx().send_viewport_cmd(command);
    }
}

/// Contorno da janela e bordas para redimensionar. Chamar depois de tudo.
pub fn finish(ui: &mut Ui, frame: &eframe::Frame) {
    if fastframe_titlebar::visible(ui.ctx()) {
        let rect = ui.ctx().content_rect().shrink(0.5);
        let color = tokens(ui.ctx()).colors.foreground.gamma_multiply(0.12);
        let radius = corner(ui.ctx());
        if radius > 0 {
            ui.painter().rect_stroke(rect, radius, Stroke::new(1.0, color), egui::StrokeKind::Middle);
        }
    }
    fastframe_titlebar::resize(ui);
    fastframe_titlebar::window_menu(frame, ui.ctx());
}
