//! Tela "Meus domínios": uma lista do que cada um abre. Registrar e ajustar é no
//! site registro.bl.

use std::collections::HashMap;

use egui::Ui;
use fastframe_ui::{Button, GroupBox, Input, Label, Progress, TextRole};

use super::widgets::{Tone, column, hint, muted, open, page, rule, state};
use crate::api::ApiError;
use crate::api::models::{Https, KeyState, RegistrySite};
use crate::domains::{Domain, Health, Opens, Portfolio};
use crate::service::Service;

/// Onde os domínios são registrados e ajustados. O site pede a este Agent que assine.
const REGISTRY: &str = "https://registro.bl/";
/// Largura das colunas de situação e de botões.
const STATE: f32 = 164.0;
const ACTIONS: f32 = 72.0;
/// A partir de quantos domínios aparece o filtro.
const FILTER_FROM: usize = 8;

#[derive(Default)]
pub struct DomainsView {
    portfolio: Option<Portfolio>,
    loading: bool,
    error: Option<String>,
    filter: String,
    /// Quais programas responderam na última conferência.
    alive: HashMap<String, bool>,
}

impl DomainsView {
    // ------------------------------------------------------------- eventos

    /// Pede a lista de novo, se ainda não foi pedida.
    pub fn reload(&mut self, service: &Service) {
        if !std::mem::replace(&mut self.loading, true) {
            service.portfolio();
        }
    }

    /// A lista mostrada é de antes de a pessoa entrar ou sair da conta?
    pub fn outdated(&self, signed_in: bool) -> bool {
        match &self.portfolio {
            Some(p) => p.signed_in != signed_in,
            // A consulta falhou, por exemplo com o Agent ainda lendo a conta.
            None => self.error.is_some() && !self.loading,
        }
    }

    /// A conta mudou: o que está na tela era da outra.
    pub fn forget(&mut self) {
        *self = Self::default();
    }

    pub fn received(&mut self, result: Result<Box<Portfolio>, ApiError>, service: &Service) {
        self.loading = false;
        let portfolio = match result {
            Ok(p) => *p,
            Err(e) => {
                self.error = Some(e.to_string());
                return;
            }
        };
        self.error = None;
        let running = portfolio.sites.iter().filter(|s| s.enabled);
        let mut targets: Vec<String> = running.filter_map(|s| s.target.clone()).collect();
        targets.sort();
        targets.dedup();
        self.alive.retain(|t, _| targets.contains(t));
        if !targets.is_empty() {
            service.probe(targets);
        }
        self.portfolio = Some(portfolio);
    }

    /// O estado do HTTPS, mais recente que o da lista.
    pub fn set_https(&mut self, https: Https) {
        if let Some(p) = &mut self.portfolio {
            p.https = https;
        }
    }

    pub fn probed(&mut self, result: HashMap<String, bool>) {
        self.alive.extend(result);
    }

    // ------------------------------------------------------------- desenho

    /// Para onde a pessoa pediu para ir, fora desta tela. `key`: a chave
    /// da conta neste computador. `site`: se o registro.bl abre e funciona aqui.
    pub fn show(&mut self, ui: &mut Ui, key: KeyState, site: RegistrySite, service: &Service) -> Leave {
        let mut out = Out::default();
        // Fora da tela enquanto é desenhado, para ela poder mudar o resto.
        let portfolio = self.portfolio.take();
        page(ui, "dominios", |ui| match &portfolio {
            None => self.first_load(ui, &mut out),
            Some(p) if !p.signed_in => locked(ui, key, &mut out),
            Some(p) => self.list(ui, p, site, &mut out),
        });
        self.portfolio = portfolio;
        if out.reload {
            self.reload(service);
        }
        Leave { panel: out.panel, account: out.account, settings: out.settings }
    }

    fn first_load(&self, ui: &mut Ui, out: &mut Out) {
        title(ui, "Meus domínios");
        match &self.error {
            Some(e) => {
                state(ui, Tone::Bad, e);
                ui.add_space(6.0);
                if ui.add(Button::new("Tentar de novo").loading(self.loading)).clicked() {
                    out.reload = true;
                }
            }
            None => {
                ui.horizontal(|ui| {
                    ui.add(Progress::new().small().label("Carregando"));
                    muted(ui, "Carregando seus domínios…");
                });
            }
        }
    }

    fn list(&mut self, ui: &mut Ui, p: &Portfolio, site: RegistrySite, out: &mut Out) {
        ui.horizontal(|ui| {
            title(ui, "Meus domínios");
            ui.with_layout(egui::Layout::right_to_left(egui::Align::Center), |ui| {
                let button = Button::ghost("Atualizar").small();
                if ui.add(button.loading(self.loading).disabled(self.loading)).clicked() {
                    out.reload = true;
                }
            });
        });
        ui.add_space(6.0);
        registry_box(ui, site, out);
        ui.add_space(12.0);
        if let Some(e) = &self.error {
            state(ui, Tone::Attention, &format!("A lista pode estar desatualizada. {e}"));
            ui.add_space(4.0);
        }
        if p.domains.is_empty() {
            ui.add(Label::new("Você ainda não tem domínios").font(TextRole::Title3));
            let text = if site == RegistrySite::Ready {
                "Registre o primeiro no site. Ele aparece aqui sozinho, em alguns segundos."
            } else {
                "Quando você tiver um, ele aparece aqui sozinho."
            };
            muted(ui, text);
            return;
        }
        if p.domains.len() >= FILTER_FROM {
            let filter =
                Input::search(&mut self.filter).id_salt("filtro").placeholder("Filtrar meus domínios");
            ui.add(filter.accessibility_label("Filtrar meus domínios").clear_on_escape(true).width(300.0));
            ui.add_space(4.0);
        }
        let filter = self.filter.trim().to_lowercase();
        let shown = p.domains.iter().filter(|d| p.hosts(d).iter().any(|h| h.contains(&filter)));
        let (used, idle): (Vec<&Domain>, Vec<&Domain>) =
            shown.partition(|d| p.hosts(d).iter().any(|h| p.opens(d, h) != Opens::Nothing));
        if used.is_empty() && idle.is_empty() {
            muted(ui, "Nenhum domínio seu tem esse nome.");
        }
        for (label, group) in [("Em uso", used), ("Sem nada escolhido", idle)] {
            if group.is_empty() {
                continue;
            }
            ui.add(Label::new(label).secondary(format!("({})", group.len())).font(TextRole::Headline));
            GroupBox::new().outline().show(ui, |ui| {
                ui.spacing_mut().item_spacing.y = 10.0;
                for (i, d) in group.into_iter().enumerate() {
                    if i > 0 {
                        rule(ui);
                    }
                    self.domain_rows(ui, p, d);
                }
            });
            ui.add_space(8.0);
        }
        hint(ui, "Transferir um domínio e publicar uma pasta ficam no painel completo.");
        out.panel |= ui.add(Button::ghost("Abrir o painel completo").small()).clicked();
    }

    /// O domínio e, abaixo dele, os outros endereços que ele tem.
    fn domain_rows(&self, ui: &mut Ui, p: &Portfolio, d: &Domain) {
        for host in p.hosts(d) {
            let opens = p.opens(d, &host);
            let health = p.health(d, &host, |target| self.alive.get(target).copied());
            let site = p.site(&host);
            let link = site.map_or(matches!(opens, Opens::Elsewhere(_) | Opens::SameAs(_)), |s| s.enabled);
            row(
                ui,
                |ui| {
                    let main = host == d.name();
                    ui.add(Label::new(&host).font(if main { TextRole::Headline } else { TextRole::Body }));
                    hint(ui, &opens.describe());
                },
                health,
                |ui| {
                    if link && ui.add(Button::ghost("Abrir").small()).clicked() {
                        open(ui, format!("https://{host}/"));
                    }
                },
            );
        }
    }
}

/// O que a pessoa pediu neste quadro.
#[derive(Default)]
struct Out {
    /// Abrir o painel completo.
    panel: bool,
    /// Ir para Minha conta.
    account: bool,
    /// Ir para Ajustes.
    settings: bool,
    /// Pedir a lista de novo.
    reload: bool,
}

pub struct Leave {
    pub panel: bool,
    pub account: bool,
    pub settings: bool,
}

fn title(ui: &mut Ui, text: &str) {
    ui.add(Label::new(text).font(TextRole::LargeTitle));
}

/// Linha com texto, situação e botões, em colunas alinhadas entre as linhas.
fn row(ui: &mut Ui, text: impl FnOnce(&mut Ui), health: Health, actions: impl FnOnce(&mut Ui)) {
    let gap = ui.spacing().item_spacing.x;
    ui.horizontal_top(|ui| {
        let width = (ui.available_width() - STATE - ACTIONS - 2.0 * gap).max(120.0);
        column(ui, width, text);
        column(ui, STATE, |ui| {
            state(ui, tone(health), health.label());
            if let Some(advice) = health.advice() {
                hint(ui, advice);
            }
        });
        let layout = egui::Layout::right_to_left(egui::Align::Min);
        ui.allocate_ui_with_layout(egui::vec2(ui.available_width(), 0.0), layout, actions);
    });
}

fn tone(health: Health) -> Tone {
    match health {
        Health::Up => Tone::Good,
        Health::Astray
        | Health::NoHttps
        | Health::PortTaken
        | Health::Down
        | Health::Uncertified
        | Health::Plain => Tone::Attention,
        Health::Unused | Health::Remote | Health::Off | Health::Checking => Tone::Quiet,
    }
}

/// Leva ao site em que os domínios são registrados e ajustados, ou ao que falta para ele
/// funcionar aqui.
fn registry_box(ui: &mut Ui, site: RegistrySite, out: &mut Out) {
    GroupBox::new().fill().show(ui, |ui| {
        ui.spacing_mut().item_spacing.y = 8.0;
        ui.set_width(ui.available_width());
        ui.add(Label::new("Registrar e ajustar domínios").font(TextRole::Headline));
        muted(ui, "Tudo isso é feito no site registro.bl. Ele nunca recebe a sua chave: quem assina os pedidos com ela é este programa.");
        match site {
            RegistrySite::Ready => {
                if ui.add(Button::primary("Abrir o registro.bl")).clicked() {
                    open(ui, REGISTRY);
                }
                hint(ui, "Na primeira vez, o site pede a sua autorização para usar este programa.");
            }
            RegistrySite::NoDns => {
                state(ui, Tone::Attention, "O site só abre com os endereços .bl ativados neste computador");
                out.settings |= ui.add(Button::primary("Ir para Ajustes")).clicked();
            }
            RegistrySite::Refused => {
                state(ui, Tone::Attention, "O acesso a este Agent está aberto para a rede, e assim o site não pode usá-lo");
                hint(ui, "Neste caso, use o painel completo.");
                out.panel |= ui.add(Button::primary("Abrir o painel completo")).clicked();
            }
        }
    });
}

/// Sem conta aberta.
fn locked(ui: &mut Ui, key: KeyState, out: &mut Out) {
    title(ui, "Meus domínios");
    ui.add_space(6.0);
    let (heading, text) = if key == KeyState::Unregistered {
        (
            "Falta a conta desta chave",
            "Há uma chave neste computador, mas não a conta dela. Recupere a conta com a cópia de segurança para administrar seus domínios.",
        )
    } else if key.lost() {
        (
            "Falta a chave da sua conta",
            "Os domínios continuam registrados, mas só a chave permite administrá-los. Recupere a conta com a cópia de segurança.",
        )
    } else {
        (
            "Entre na sua conta",
            "Os domínios pertencem à sua conta. Entre nela, ou crie uma, para vê-los aqui e cuidar deles no site registro.bl.",
        )
    };
    ui.add(Label::new(heading).font(TextRole::Title3));
    muted(ui, text);
    ui.add_space(6.0);
    out.account |= ui.add(Button::primary("Ir para Minha conta")).clicked();
}
