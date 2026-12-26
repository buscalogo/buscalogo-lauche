//! Tela "Meus domínios": procurar, registrar e escolher o que cada um abre.

use std::collections::HashMap;

use egui::{Key, Ui};
use fastframe_ui::{Alert, Button, GroupBox, Input, Label, Link, Picker, Progress, TextRole, picker_styles};

use super::editor::{Form, Output};
use super::widgets::{Tone, column, hint, muted, open, page, rule, state};
use crate::api::ApiError;
use crate::api::models::{Availability, Https, KeyState};
use crate::domains::{COMMON_PORTS, Choice, Domain, Health, Opens, Portfolio, valid_domain_label};
use crate::service::Service;

const TLDS: [&str; 2] = [".bl", ".lo"];
/// Largura das colunas de situação e de botões.
const STATE: f32 = 164.0;
const ACTIONS: f32 = 178.0;
/// A partir de quantos domínios aparece o filtro.
const FILTER_FROM: usize = 8;

#[derive(Default)]
enum Search {
    #[default]
    Idle,
    Looking(String),
    Free(String),
    Registering(String),
    /// Resposta final: não dá para registrar.
    Answer(String),
}

/// Aviso no alto da tela, com o tom.
type Note = Option<(Tone, String)>;

#[derive(Default)]
pub struct DomainsView {
    portfolio: Option<Portfolio>,
    loading: bool,
    error: Option<String>,
    label: String,
    tld: usize,
    search: Search,
    filter: String,
    /// O domínio aberto.
    current: Option<String>,
    /// Domínio recém-registrado, a abrir quando a lista chegar.
    open_next: Option<String>,
    form: Option<Form>,
    note: Note,
    saving: bool,
    /// Quais programas responderam na última conferência.
    alive: HashMap<String, bool>,
}

impl DomainsView {
    // ------------------------------------------------------------- eventos

    /// Há um domínio aberto para mudar, ou um nome sendo procurado?
    pub fn editing(&self) -> bool {
        self.form.is_some() || !self.label.is_empty()
    }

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
        if self.current.as_ref().is_some_and(|c| portfolio.domain(c).is_none()) {
            self.current = None;
            self.form = None;
        }
        // O próximo passo de um domínio novo já fica aberto.
        if let Some(name) = self.open_next.take()
            && let Some(d) = portfolio.domain(&name)
        {
            self.form = Some(Form::new(&portfolio, d, Some(&name)));
            service.scan(scannable(&portfolio));
            self.current = Some(name);
        }
        self.portfolio = Some(portfolio);
    }

    /// O estado do HTTPS, mais recente que o da lista.
    pub fn set_https(&mut self, https: Https) {
        if let Some(p) = &mut self.portfolio {
            p.https = https;
        }
    }

    pub fn looked(&mut self, name: &str, result: Result<Availability, ApiError>) {
        // Uma busca mais nova já tomou o lugar desta.
        if !matches!(&self.search, Search::Looking(n) if n == name) {
            return;
        }
        let mine = self.portfolio.as_ref().is_some_and(|p| p.domain(name).is_some());
        self.search = match result {
            Ok(_) if mine => {
                self.open_domain(name.to_owned());
                Search::Idle
            }
            Ok(Availability::Livre) => Search::Free(name.to_owned()),
            Ok(Availability::Registrado) => Search::Answer(format!("{name} já tem dono.")),
            Ok(Availability::Reservado) => Search::Answer(format!("{name} é um nome reservado.")),
            Ok(Availability::Invalido) => {
                Search::Answer("Use só letras sem acento, números e hífen.".to_owned())
            }
            Err(e) => Search::Answer(e.to_string()),
        };
    }

    pub fn registered(&mut self, name: &str, result: Result<(), ApiError>, service: &Service) {
        self.search = match result {
            Ok(()) => {
                self.label.clear();
                self.open_domain(name.to_owned());
                self.note =
                    Some((Tone::Good, format!("Pronto, {name} é seu. Agora escolha o que abre nele.")));
                self.open_next = Some(name.to_owned());
                self.reload_again(service);
                Search::Idle
            }
            Err(e) => Search::Answer(e.to_string()),
        };
    }

    pub fn saved(&mut self, result: Result<String, String>, service: &Service) {
        self.saving = false;
        match result {
            Ok(text) => {
                self.form = None;
                self.note = Some((Tone::Good, text));
            }
            // O que a pessoa digitou continua na tela.
            Err(e) => match &mut self.form {
                Some(form) => form.error = Some(e),
                None => self.note = Some((Tone::Bad, e)),
            },
        }
        // Também depois de um erro: parte da mudança pode ter sido salva.
        self.reload_again(service);
    }

    pub fn probed(&mut self, result: HashMap<String, bool>, service: &Service) {
        let waiting = self.form.as_mut().and_then(|form| {
            let target = match &form.checking {
                Some((_, Choice::Program(t))) => t.clone(),
                _ => return None,
            };
            form.checked(&target, *result.get(&target)?)
        });
        self.alive.extend(result);
        if let Some((host, choice)) = waiting {
            self.save(&host, &choice, service);
        }
    }

    pub fn scanned(&mut self, ports: Vec<u16>) {
        if let Some(form) = &mut self.form {
            form.found = Some(ports);
        }
    }

    /// A lista em andamento pode ser de antes da mudança: pede outra.
    fn reload_again(&mut self, service: &Service) {
        self.loading = true;
        service.portfolio();
    }

    // --------------------------------------------------------------- ações

    fn open_domain(&mut self, name: String) {
        self.current = Some(name);
        self.form = None;
        self.note = None;
    }

    fn open_form(&mut self, host: Option<&str>, service: &Service) {
        let Some(p) = &self.portfolio else { return };
        let Some(d) = self.current.as_ref().and_then(|c| p.domain(c)) else { return };
        self.form = Some(Form::new(p, d, host));
        self.note = None;
        service.scan(scannable(p));
    }

    fn save(&mut self, host: &str, choice: &Choice, service: &Service) {
        let Some(p) = &self.portfolio else { return };
        let Some(d) = self.current.as_ref().and_then(|c| p.domain(c)) else { return };
        let done = match choice {
            Choice::Nothing => format!("{host} não abre mais nada."),
            Choice::Remove => format!("{host} foi excluído."),
            _ => format!("Pronto. {host} foi salvo."),
        };
        match p.plan(d, host, choice) {
            Ok(steps) => {
                self.saving = true;
                service.save(steps, done);
            }
            Err(e) => {
                if let Some(form) = &mut self.form {
                    form.error = Some(e);
                }
            }
        }
    }

    fn submit(&mut self, host: String, choice: Choice, service: &Service) {
        if let Some(form) = &mut self.form
            && form.needs_check(&choice)
            && let Choice::Program(target) = &choice
        {
            service.probe(vec![target.clone()]);
            form.checking = Some((host, choice));
            return;
        }
        self.save(&host, &choice, service);
    }

    fn look_up(&mut self, service: &Service) {
        let typed = self.label.trim().to_lowercase();
        // Quem digita a terminação junto escolhe por ali.
        let (label, tld) = TLDS
            .iter()
            .enumerate()
            .find_map(|(i, t)| Some((typed.strip_suffix(t)?.to_owned(), i)))
            .unwrap_or((typed, self.tld));
        if !valid_domain_label(&label) {
            self.search = Search::Answer("Use só letras sem acento, números e hífen.".to_owned());
            return;
        }
        self.tld = tld;
        let name = format!("{label}{}", TLDS[tld]);
        self.label = label;
        self.search = Search::Looking(name.clone());
        service.lookup(name);
    }

    fn act(&mut self, action: Action, service: &Service) {
        match action {
            Action::Open(name) => self.open_domain(name),
            Action::Back => {
                self.current = None;
                self.form = None;
                self.note = None;
            }
            Action::Edit(host) => self.open_form(host.as_deref(), service),
            Action::CloseForm => self.form = None,
            Action::Submit(host, choice) => self.submit(host, choice, service),
            Action::Switch(host, on) => {
                let steps = self.portfolio.as_ref().map(|p| p.switch(&host, on)).unwrap_or_default();
                let done =
                    if on { format!("{host} está ligado.") } else { format!("{host} foi desligado.") };
                self.note = None;
                self.saving = true;
                service.save(steps, done);
            }
            Action::LookUp => self.look_up(service),
            Action::Register(name) => {
                self.search = Search::Registering(name.clone());
                service.register(name);
            }
            Action::Reload => self.reload(service),
        }
    }

    // ------------------------------------------------------------- desenho

    /// Para onde a pessoa pediu para ir, fora desta tela. `key`: a chave
    /// da conta neste computador.
    pub fn show(&mut self, ui: &mut Ui, key: KeyState, service: &Service) -> Leave {
        let mut out = Out::default();
        // Fora da tela enquanto é desenhado, para ela poder mudar o resto.
        let portfolio = self.portfolio.take();
        let id = self.current.clone().unwrap_or_default();
        page(ui, &format!("dominios-{id}"), |ui| match &portfolio {
            None => self.first_load(ui, &mut out),
            Some(p) if p.light_client || !p.signed_in => locked(ui, p, key, &mut out),
            Some(p) => match self.current.as_ref().and_then(|c| p.domain(c)) {
                Some(d) => self.domain(ui, p, d, &mut out),
                None => self.list(ui, p, &mut out),
            },
        });
        self.portfolio = portfolio;
        for action in out.actions {
            self.act(action, service);
        }
        Leave { panel: out.panel, account: out.account }
    }

    fn first_load(&self, ui: &mut Ui, out: &mut Out) {
        title(ui, "Meus domínios");
        match &self.error {
            Some(e) => {
                state(ui, Tone::Bad, e);
                ui.add_space(6.0);
                if ui.add(Button::new("Tentar de novo").loading(self.loading)).clicked() {
                    out.actions.push(Action::Reload);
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

    fn list(&mut self, ui: &mut Ui, p: &Portfolio, out: &mut Out) {
        ui.horizontal(|ui| {
            title(ui, "Meus domínios");
            ui.with_layout(egui::Layout::right_to_left(egui::Align::Center), |ui| {
                let button = Button::ghost("Atualizar").small();
                if ui.add(button.loading(self.loading).disabled(self.loading)).clicked() {
                    out.actions.push(Action::Reload);
                }
            });
        });
        ui.add_space(6.0);
        self.search_box(ui, out);
        ui.add_space(12.0);
        self.messages(ui);
        if p.domains.is_empty() {
            ui.add(Label::new("Você ainda não tem domínios").font(TextRole::Title3));
            muted(ui, "Procure um nome acima. Se estiver livre, ele é seu em um clique.");
            return;
        }
        if p.domains.len() >= FILTER_FROM {
            let filter =
                Input::search(&mut self.filter).id_salt("filtro").placeholder("Filtrar meus domínios");
            ui.add(filter.accessibility_label("Filtrar meus domínios").clear_on_escape(true).width(300.0));
            ui.add_space(4.0);
        }
        let filter = self.filter.trim().to_lowercase();
        let shown = p.domains.iter().filter(|d| d.name().contains(&filter));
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
                    self.summary_row(ui, p, d, out);
                }
            });
            ui.add_space(8.0);
        }
    }

    fn search_box(&mut self, ui: &mut Ui, out: &mut Out) {
        let busy = matches!(self.search, Search::Looking(_) | Search::Registering(_));
        GroupBox::new().fill().show(ui, |ui| {
            ui.spacing_mut().item_spacing.y = 8.0;
            ui.add(Label::new("Registrar um domínio novo").font(TextRole::Headline));
            ui.horizontal(|ui| {
                let field = Input::new(&mut self.label)
                    .id_salt("procurar")
                    .accessibility_label("Nome do domínio")
                    .placeholder("padaria")
                    .char_limit(66)
                    .width((ui.available_width() - 230.0).clamp(160.0, 340.0))
                    .disabled(busy)
                    .show(ui);
                let tlds = Picker::new("terminacao", &mut self.tld).items(TLDS.into_iter().enumerate());
                let picked = ui
                    .add(tlds.style(&picker_styles::Segmented).label("Terminação").disabled(busy))
                    .changed();
                if field.response.changed() || picked {
                    self.search = Search::Idle;
                }
                let empty = self.label.trim().is_empty();
                let looking = matches!(self.search, Search::Looking(_));
                let button = Button::new("Procurar").loading(looking).disabled(busy || empty);
                if (ui.add(button).clicked() || field.submitted) && !busy && !empty {
                    out.actions.push(Action::LookUp);
                }
            });
            match &self.search {
                Search::Idle => {}
                Search::Looking(name) => {
                    muted(ui, &format!("Procurando {name}…"));
                }
                Search::Free(name) => {
                    ui.horizontal(|ui| {
                        ui.set_min_height(36.0);
                        state(ui, Tone::Good, &format!("{name} está livre"));
                        if ui.add(Button::primary(format!("Registrar {name}"))).clicked() {
                            out.actions.push(Action::Register(name.clone()));
                        }
                    });
                    hint(ui, "O registro é público na rede e fica ligado à sua conta.");
                }
                Search::Registering(name) => {
                    muted(ui, &format!("Registrando {name}… Isso pode levar até um minuto."));
                }
                Search::Answer(text) => state(ui, Tone::Attention, text),
            }
        });
    }

    fn summary_row(&self, ui: &mut Ui, p: &Portfolio, d: &Domain, out: &mut Out) {
        let opens = p.opens(d, d.name());
        let more = p.hosts(d).len() - 1;
        let what = match more {
            0 => opens.describe(),
            1 => format!("{}, e mais 1 endereço", opens.describe()),
            n => format!("{}, e mais {n} endereços", opens.describe()),
        };
        let health = self.health(p, d, d.name());
        row(
            ui,
            |ui| {
                ui.add(Label::new(d.name()).font(TextRole::Headline));
                hint(ui, &what);
            },
            health,
            |ui| {
                if ui.add(Button::new("Configurar").small()).clicked() {
                    out.actions.push(Action::Open(d.name().to_owned()));
                }
                if p.site(d.name()).is_some_and(|s| s.enabled)
                    && ui.add(Button::ghost("Abrir").small()).clicked()
                {
                    open(ui, format!("https://{}/", d.name()));
                }
            },
        );
    }

    fn health(&self, p: &Portfolio, d: &Domain, host: &str) -> Health {
        p.health(d, host, |target| self.alive.get(target).copied())
    }

    /// Resultado da última ação ou falha ao atualizar a lista.
    fn messages(&self, ui: &mut Ui) {
        if let Some((tone, text)) = &self.note {
            let alert = match tone {
                Tone::Good => Alert::success(text.as_str()),
                _ => Alert::error(text.as_str()),
            };
            ui.add(alert);
            ui.add_space(4.0);
        }
        if let Some(e) = &self.error {
            state(ui, Tone::Attention, &format!("A lista pode estar desatualizada. {e}"));
            ui.add_space(4.0);
        }
    }

    fn domain(&mut self, ui: &mut Ui, p: &Portfolio, d: &Domain, out: &mut Out) {
        let busy = self.saving || self.form.as_ref().is_some_and(|f| f.checking.is_some());
        let back = Button::ghost("← Meus domínios").small();
        let escape = !busy && self.form.is_none() && ui.input(|i| i.key_pressed(Key::Escape));
        if ui.add(back.disabled(busy)).clicked() || escape {
            out.actions.push(Action::Back);
        }
        title(ui, d.name());
        muted(ui, "Escolha o que aparece quando alguém digita cada endereço.");
        ui.add_space(6.0);
        self.messages(ui);

        GroupBox::new().outline().show(ui, |ui| {
            ui.spacing_mut().item_spacing.y = 10.0;
            for (i, host) in p.hosts(d).iter().enumerate() {
                if i > 0 {
                    rule(ui);
                }
                self.host_row(ui, p, d, host, busy, out);
                if self.form.as_ref().is_some_and(|f| f.host.as_ref() == Some(host)) {
                    self.editor(ui, p, d, out);
                }
            }
        });
        ui.add_space(6.0);
        if self.form.as_ref().is_some_and(|f| f.host.is_none()) {
            self.editor(ui, p, d, out);
        } else {
            let button = Button::new(format!("Criar outro endereço em {}", d.name()));
            if ui.add(button.disabled(busy)).clicked() {
                out.actions.push(Action::Edit(None));
            }
        }

        ui.add_space(14.0);
        ui.add(Label::new("Endereço na rede").font(TextRole::Headline));
        for address in &d.addresses {
            let here = if p.is_here(address) { " (este computador)" } else { "" };
            hint(ui, &format!("{address}{here}"));
        }
        ui.add_space(6.0);
        hint(ui, "Para transferir um domínio, use o painel completo.");
        out.panel |= ui.add(Button::ghost("Abrir o painel completo").small()).clicked();
    }

    fn host_row(&self, ui: &mut Ui, p: &Portfolio, d: &Domain, host: &str, busy: bool, out: &mut Out) {
        let opens = p.opens(d, host);
        let site = p.site(host);
        let link = site.map_or(matches!(opens, Opens::Elsewhere(_) | Opens::SameAs(_)), |s| s.enabled);
        let editing = self.form.as_ref().is_some_and(|f| f.host.as_deref() == Some(host));
        row(
            ui,
            |ui| {
                if link {
                    let response = ui.add(Link::new(egui::RichText::new(host).strong()));
                    if response.on_hover_text("Abrir no navegador").clicked() {
                        open(ui, format!("https://{host}/"));
                    }
                } else {
                    ui.add(Label::new(host).font(TextRole::Headline));
                }
                hint(ui, &opens.describe());
            },
            self.health(p, d, host),
            |ui| {
                if site.is_some_and(|s| !s.editable) {
                    out.panel |= ui.add(Button::new("Mudar no painel").small()).clicked();
                    return;
                }
                let label = if opens == Opens::Nothing { "Escolher" } else { "Mudar" };
                if !editing && ui.add(Button::new(label).small().disabled(busy)).clicked() {
                    out.actions.push(Action::Edit(Some(host.to_owned())));
                }
                if let Some(site) = site {
                    let label = if site.enabled { "Desligar" } else { "Ligar" };
                    if ui.add(Button::ghost(label).small().disabled(busy)).clicked() {
                        out.actions.push(Action::Switch(host.to_owned(), !site.enabled));
                    }
                }
            },
        );
    }

    fn editor(&mut self, ui: &mut Ui, p: &Portfolio, d: &Domain, out: &mut Out) {
        let Some(form) = &mut self.form else { return };
        match form.show(ui, p, d, self.saving) {
            Output::Idle => {}
            Output::Cancel => out.actions.push(Action::CloseForm),
            Output::Submit(host, choice) => out.actions.push(Action::Submit(host, choice)),
        }
    }
}

/// O que a pessoa pediu neste quadro.
enum Action {
    Open(String),
    Back,
    /// Abrir o formulário deste endereço, ou de um novo.
    Edit(Option<String>),
    CloseForm,
    Submit(String, Choice),
    Switch(String, bool),
    LookUp,
    Register(String),
    Reload,
}

#[derive(Default)]
struct Out {
    actions: Vec<Action>,
    /// Abrir o painel completo.
    panel: bool,
    /// Ir para Minha conta.
    account: bool,
}

pub struct Leave {
    pub panel: bool,
    pub account: bool,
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

/// Sem conta aberta, ou no cliente leve.
fn locked(ui: &mut Ui, p: &Portfolio, key: KeyState, out: &mut Out) {
    title(ui, "Meus domínios");
    ui.add_space(6.0);
    if p.light_client {
        ui.add(Label::new("Este computador usa o BuscaLogo DNS").font(TextRole::Title3));
        muted(ui, "Nele, os domínios são registrados e administrados pelo painel completo.");
        ui.add_space(6.0);
        out.panel |= ui.add(Button::primary("Abrir o painel completo")).clicked();
    } else {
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
                "Os domínios pertencem à sua conta. Entre nela, ou crie uma, para registrar e administrar.",
            )
        };
        ui.add(Label::new(heading).font(TextRole::Title3));
        muted(ui, text);
        ui.add_space(6.0);
        out.account |= ui.add(Button::primary("Ir para Minha conta")).clicked();
    }
}

/// Portas comuns que podem ser publicadas.
fn scannable(p: &Portfolio) -> Vec<u16> {
    COMMON_PORTS.into_iter().filter(|port| !p.own_ports.contains(port)).collect()
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn busca_antiga_nao_troca_a_resposta() {
        let mut v = DomainsView { search: Search::Looking("nova.bl".into()), ..Default::default() };
        v.looked("velha.bl", Ok(Availability::Livre));
        assert!(matches!(&v.search, Search::Looking(n) if n == "nova.bl"));
        v.looked("nova.bl", Ok(Availability::Livre));
        assert!(matches!(&v.search, Search::Free(n) if n == "nova.bl"));
    }
}
