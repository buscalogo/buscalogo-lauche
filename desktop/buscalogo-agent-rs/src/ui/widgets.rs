//! Peças pequenas usadas por mais de uma tela.

use egui::text::{LayoutJob, TextFormat, TextWrapping};
use egui::{Align2, Color32, OpenUrl, Pos2, Rect, Response, Sense, TextureHandle, TextureOptions, Ui, vec2};
use fastframe_ui::{Icon, Label, TextRole, tokens};

use super::theme::signals;

/// Texto de uma linha, cortado com reticências em `width`.
pub fn text_line(ui: &Ui, pos: Pos2, align: Align2, width: f32, text: &str, role: TextRole, color: Color32) {
    let mut job = LayoutJob::single_section(
        text.to_owned(),
        TextFormat { font_id: role.font_id(ui.ctx()), color, ..TextFormat::default() },
    );
    job.wrap = TextWrapping::truncate_at_width(width);
    let galley = ui.painter().layout_job(job);
    let rect = align.anchor_size(pos, galley.size());
    ui.painter().galley(rect.min, galley, color);
}

/// Conteúdo de uma tela: rola, com margens e largura de leitura.
pub fn page(ui: &mut Ui, id: &str, add: impl FnOnce(&mut Ui)) {
    egui::ScrollArea::vertical().id_salt(id).auto_shrink(false).show(ui, |ui| {
        egui::Frame::new().inner_margin(egui::Margin::symmetric(32, 28)).show(ui, |ui| {
            ui.set_width(ui.available_width().min(780.0));
            ui.spacing_mut().item_spacing.y = 8.0;
            add(ui);
        });
    });
}

/// O tom de uma situação.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum Tone {
    Good,
    Attention,
    Bad,
    Quiet,
}

impl Tone {
    pub fn color(self, ui: &Ui) -> Color32 {
        let signals = signals(ui.visuals().dark_mode);
        match self {
            Self::Good => signals.good,
            Self::Attention => signals.attention,
            Self::Bad => signals.bad,
            Self::Quiet => tokens(ui.ctx()).colors.muted_foreground,
        }
    }

    /// Cada tom tem uma forma própria, para não depender só da cor.
    fn icon(self) -> Icon {
        match self {
            Self::Good => Icon::CircleCheck,
            Self::Attention => Icon::TriangleAlert,
            Self::Bad => Icon::CircleX,
            Self::Quiet => Icon::Circle,
        }
    }
}

pub fn muted(ui: &mut Ui, text: &str) -> Response {
    let color = tokens(ui.ctx()).colors.muted_foreground;
    ui.add(Label::new(text).color(color))
}

pub fn hint(ui: &mut Ui, text: &str) -> Response {
    let color = tokens(ui.ctx()).colors.muted_foreground;
    ui.add(Label::new(text).font(TextRole::Subheadline).color(color))
}

/// Ícone e texto na cor do tom.
pub fn state(ui: &mut Ui, tone: Tone, text: &str) {
    let color = tone.color(ui);
    // Só da altura do texto: ao lado de um botão, a linha de fora o centraliza.
    ui.horizontal(|ui| {
        ui.spacing_mut().item_spacing.x = 7.0;
        let line = ui.text_style_height(&egui::TextStyle::Body).max(18.0);
        let (rect, _) = ui.allocate_exact_size(vec2(15.0, line), Sense::hover());
        tone.icon().paint(ui.painter(), Rect::from_center_size(rect.center(), vec2(15.0, 15.0)), color);
        ui.add(Label::new(text).color(color));
    });
}

/// Uma coluna de largura fixa em uma linha.
pub fn column<R>(ui: &mut Ui, width: f32, add: impl FnOnce(&mut Ui) -> R) -> R {
    ui.allocate_ui_with_layout(vec2(width, 0.0), egui::Layout::top_down(egui::Align::Min), |ui| {
        ui.set_width(width);
        ui.spacing_mut().item_spacing.y = 3.0;
        add(ui)
    })
    .inner
}

pub fn open(ui: &Ui, url: impl ToString) {
    ui.ctx().open_url(OpenUrl::new_tab(url));
}

/// O mascote como textura, com `height` pontos de altura.
pub fn load_mascot(ctx: &egui::Context, height: f32) -> TextureHandle {
    let pixels = (height * ctx.pixels_per_point().max(1.0)).ceil() as u32;
    let image = crate::desktop::mascot(pixels);
    let size = [image.width() as usize, image.height() as usize];
    let image = egui::ColorImage::from_rgba_unmultiplied(size, image.as_raw());
    ctx.load_texture("mascote", image, TextureOptions::LINEAR)
}

/// Mostra o mascote com a altura pedida.
pub fn mascot(ui: &mut Ui, texture: &TextureHandle, height: f32) {
    let size = texture.resolution_vec2();
    ui.add(egui::Image::new((texture.id(), size * (height / size.y))).alt_text("Mascote do BuscaLogo"));
}

/// Linha fina entre itens de uma lista. É só enfeite: leitores de tela não a
/// anunciam.
pub fn rule(ui: &mut Ui) {
    let (rect, _) = ui.allocate_exact_size(vec2(ui.available_width(), 1.0), Sense::hover());
    ui.painter().rect_filled(rect, 0.0, tokens(ui.ctx()).colors.border);
}
