//! Interface em egui, com fontes, tema e componentes do FastFrame.
//!
//! Aqui não há rede nem espera: a interface pede ao [`Service`] e lê o que já
//! chegou. O [`App`] vive mais que a janela: fechada para a bandeja, ela é
//! destruída, com a memória de vídeo, e o app continua com pouca memória.

mod account;
mod certificates;
mod domains;
mod home;
mod settings;
mod sidebar;
mod situation;
mod theme;
mod title_bar;
mod widgets;

use std::sync::Arc;
use std::sync::mpsc::Receiver;
use std::time::{Duration, Instant};

use egui::{CornerRadius, Frame, Key, Modifiers, TextureHandle, Ui, ViewportCommand};
use fastframe_shell::window::Geometry;
use fastframe_shell::{Closed, Headless, Held, Resident};
use fastframe_ui::{Alert, Button, Label, Progress, TextRole, tokens};

use crate::api::ApiError;
use crate::config::{Appearance, Config, Store, WindowState};
use crate::daemon::Kind;
use crate::desktop::{Desktop, TrayEvent, icon};
use crate::identity::{APP_ID, APP_NAME};
use crate::relaunch::{Relaunch, Resume};
use crate::service::{Event, Overview, Service, UpdateStep, updated};
use crate::session::Session;
use account::AccountView;
use certificates::Certificates;
use domains::DomainsView;
use settings::SettingsView;
use sidebar::Clicked;
use situation::SituationView;

/// Intervalo entre consultas com a janela à vista e só com a bandeja.
const REFRESH: Duration = Duration::from_secs(10);
const REFRESH_WAITING: Duration = Duration::from_secs(3);
const REFRESH_HIDDEN: Duration = Duration::from_secs(60);
const MASCOT: f32 = 72.0;

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum Section {
    Home,
    Domains,
    Account,
    Situation,
    Settings,
}

/// O que o app precisa para existir.
pub struct Parts {
    pub store: Store,
    pub config: Config,
    pub service: Service,
    pub events: Receiver<Event>,
    pub desktop: Desktop,
    pub session: Session,
    /// `None` onde a janela não se troca sozinha.
    pub relaunch: Option<Arc<Relaunch>>,
}

pub struct App {
    store: Store,
    config: Config,
    service: Service,
    events: Receiver<Event>,
    desktop: Desktop,
    section: Section,
    /// Última resposta boa do Agent.
    overview: Option<Overview>,
    /// Por que a última consulta falhou.
    down: Option<ApiError>,
    /// A janela está abrindo o Agent.
    starting: bool,
    /// Já tentou abrir o Agent sozinha. Depois disso, só a pedido: quem o parou
    /// pode ter feito de propósito.
    tried: bool,
    /// Por que o Agent não abriu.
    start_error: Option<String>,
    /// Há uma consulta em andamento?
    asking: bool,
    asked: Option<Instant>,
    domains: DomainsView,
    account: AccountView,
    situation: SituationView,
    settings: SettingsView,
    certificates: Certificates,
    /// A consulta em andamento é de antes de a conta mudar.
    stale: bool,
    mascot: Option<TextureHandle>,
    session: Session,
    /// O instalador ou o fim da sessão pediu para fechar.
    ending: bool,
    /// Desde quando o Agent não consegue consultar a conta.
    unread_since: Option<Instant>,
    relaunch: Option<Arc<Relaunch>>,
    /// Esta janela substituiu a de antes da atualização, e ainda não disse.
    resumed: Option<Resume>,
    /// A versão do Agent quando esta janela o encontrou.
    first_version: Option<String>,
    /// O Agent mudou de versão com esta janela aberta.
    outdated: bool,
    /// Desde quando há um programa mais novo no lugar desta janela.
    newer_since: Option<Instant>,
    /// Já pediu ao Agent de antes da atualização para reiniciar.
    finished: bool,
    quit: bool,
    /// A janela está fechando para a bandeja.
    hide: bool,
    /// Pedido para mostrar a janela.
    show: bool,
    visible: bool,
    focused: bool,
    /// Só com o ícone perto do relógio.
    headless: bool,
    /// Quando a janela mudou de lugar ou tamanho pela última vez.
    geometry_changed: Option<Instant>,
}

/// A versão `a` vem antes da `b`? Na dúvida, não.
fn older(a: &str, b: &str) -> bool {
    let parts = |v: &str| v.split('.').map(|p| p.parse().ok()).collect::<Option<Vec<u32>>>();
    matches!((parts(a), parts(b)), (Some(a), Some(b)) if a.len() == b.len() && a < b)
}

impl App {
    pub fn new(parts: Parts) -> Self {
        let Parts { store, config, service, events, desktop, session, relaunch } = parts;
        Self {
            store,
            config,
            service,
            events,
            desktop,
            section: Section::Home,
            overview: None,
            down: None,
            starting: false,
            tried: false,
            start_error: None,
            asking: false,
            asked: None,
            domains: DomainsView::default(),
            account: AccountView::default(),
            situation: SituationView::default(),
            settings: SettingsView::default(),
            certificates: Certificates::default(),
            stale: false,
            mascot: None,
            session,
            ending: false,
            unread_since: None,
            relaunch,
            resumed: None,
            first_version: None,
            outdated: false,
            newer_since: None,
            finished: false,
            quit: false,
            hide: false,
            show: false,
            visible: false,
            focused: false,
            headless: false,
            geometry_changed: None,
        }
    }

    /// Continua de onde parou a janela que esta substituiu.
    pub fn resume(&mut self, resume: Resume) {
        if resume.ours {
            self.service.daemon.adopt();
        }
        self.resumed = Some(resume);
    }

    /// Troca esta janela pelo programa novo, se a atualização trouxe um e isso
    /// não interrompe nada.
    fn renew(&mut self) {
        let Some(relaunch) = self.relaunch.as_ref().filter(|_| !self.quit) else { return };
        if !self.outdated {
            // Um pacote instalado por fora do Agent não o reinicia: a janela nova cuida disso.
            if !relaunch.newer() {
                self.newer_since = None;
                return;
            }
            if self.newer_since.get_or_insert_with(Instant::now).elapsed() < self.service.settling {
                return;
            }
        }
        let writing = !self.headless
            && match self.section {
                Section::Account => self.account.typing(),
                _ => false,
            };
        if writing || !self.service.idle() || relaunch.asked() || !relaunch.newer() {
            return;
        }
        relaunch.ask(Resume { hidden: self.headless, ours: self.service.daemon.ours() });
    }

    /// O app vai fechar sem que a pessoa tenha pedido: o Agent continua.
    fn leaving(&self) -> bool {
        self.ending || self.relaunch.as_ref().is_some_and(|r| r.asked())
    }

    pub fn viewport(&self) -> egui::ViewportBuilder {
        let WindowState { size, position, maximized } = self.config.window;
        let builder = egui::ViewportBuilder::default()
            .with_title(APP_NAME)
            .with_app_id(APP_ID)
            .with_icon(egui::IconData { rgba: icon(128), width: 128, height: 128 })
            // Cabe em uma tela de 768 pontos de altura, com a barra de tarefas.
            .with_inner_size([1000.0, 660.0])
            .with_min_inner_size([880.0, 520.0])
            .with_decorations(!fastframe_titlebar::enabled())
            // Para os cantos arredondados da barra própria.
            .with_transparent(!cfg!(windows));
        Geometry { size, position, maximized }.apply(builder)
    }

    /// A janela ainda não tem lugar guardado?
    pub fn first_time(&self) -> bool {
        self.config.window.position.is_none()
    }

    // ------------------------------------------------------------- eventos

    fn handle(&mut self, event: Event) {
        match event {
            Event::ShowWindow => self.show = true,
            Event::Overview(result) => self.answered(result),
            Event::Portfolio(result) => self.domains.received(result, &self.service),
            Event::Certificate(result) => self.certificates.received(result),
            Event::Account { change, result } => {
                self.account.changed(change, &result);
                if let (Ok(account), Some(o)) = (result, &mut self.overview) {
                    o.account = Some(account);
                    self.domains.forget();
                }
                self.recheck();
            }
            Event::Started(result) => {
                self.starting = false;
                self.start_error = result.err();
                self.recheck();
            }
            Event::Set { setting, result } => {
                self.settings.changed(setting, result);
                self.certificates.refresh();
                self.recheck();
            }
            Event::Update(step) => {
                if matches!(step, UpdateStep::Finished(_)) {
                    self.recheck();
                }
                self.settings.update_step(step);
            }
            Event::BackupChosen(chosen) => self.account.backup_chosen(chosen),
            Event::Repaired(result) => {
                self.account.repaired(result);
                self.recheck();
            }
            Event::BackupSaved(saved) => self.account.backup_saved(saved),
            Event::Probed(result) => self.domains.probed(result),
        }
    }

    /// Confere com o Agent, sem aceitar a resposta de antes.
    fn recheck(&mut self) {
        self.stale = self.asking;
        self.asked = None;
    }

    fn answered(&mut self, result: Result<Box<Overview>, ApiError>) {
        self.asking = false;
        if std::mem::take(&mut self.stale) {
            return;
        }
        match result {
            Ok(mut o) => {
                if o.account_stuck {
                    let since = *self.unread_since.get_or_insert_with(Instant::now);
                    o.account_stuck = since.elapsed() >= self.service.account_patience;
                } else {
                    self.unread_since = None;
                }
                let signed_in = o.account.as_ref().map(|a| a.logged_in);
                let back = self.down.take().is_some();
                self.start_error = None;
                self.tried = true;
                if self.service.daemon.seen(&o.status.version) {
                    // O aviso de que ele não voltou já não vale.
                    self.settings.update_step(UpdateStep::Finished(Ok(updated(&o.status.version))));
                }
                self.desktop.set_stops_agent(if o.light() { None } else { Some(self.service.daemon.ours()) });
                let changed = signed_in.is_some_and(|s| self.domains.outdated(s));
                // Um domínio registrado no site aparece sem a pessoa pedir.
                let seen = !self.headless;
                if self.section == Section::Domains && (back || changed || seen) {
                    self.domains.reload(&self.service);
                }
                let version = &o.status.version;
                let old = matches!(self.service.daemon.kind(), Some(Kind::Program(_)))
                    && !o.light()
                    && self.service.version.is_some_and(|mine| older(version, mine));
                if old && !std::mem::replace(&mut self.finished, true) {
                    self.resumed = None;
                    self.settings.update_step(UpdateStep::Restarting);
                    self.service.finish_update(version.clone());
                }
                self.outdated |= self.first_version.get_or_insert_with(|| version.clone()) != version;
                if let Some(resume) = self.resumed.take() {
                    let text = format!("Pronto. O BuscaLogo Agent está na versão {version}.");
                    self.settings.update_step(UpdateStep::Finished(Ok(text)));
                    if !resume.hidden {
                        self.section = Section::Settings;
                        self.certificates.refresh();
                    }
                }
                if o.light() && matches!(self.section, Section::Domains | Section::Account) {
                    self.section = Section::Home;
                }
                self.domains.set_https(o.status.https());
                self.desktop.set_status(home::summary(&o).title);
                self.overview = Some(*o);
            }
            Err(e) => {
                self.unread_since = None;
                let alone = matches!(self.service.daemon.kind(), Some(Kind::Program(_)));
                if e == ApiError::Offline && alone && !std::mem::replace(&mut self.tried, true) {
                    self.start();
                }
                if e == ApiError::Offline && !self.starting && !self.service.daemon.ours() {
                    self.desktop.set_stops_agent(None);
                }
                self.desktop.set_status(if self.settings.restarting() {
                    "Atualizando o Agent"
                } else if self.starting {
                    "Abrindo o Agent"
                } else if self.overview.as_ref().is_some_and(Overview::light) {
                    "O BuscaLogo DNS não está respondendo"
                } else if e == ApiError::Offline {
                    "O Agent não está em execução"
                } else {
                    "O Agent não respondeu"
                });
                self.down = Some(e);
            }
        }
    }

    /// Abre o Agent, uma vez de cada vez.
    fn start(&mut self) {
        if !std::mem::replace(&mut self.starting, true) {
            self.start_error = None;
            self.service.start_daemon();
        }
    }

    fn ask(&mut self) {
        if !std::mem::replace(&mut self.asking, true) {
            self.asked = Some(Instant::now());
            self.service.overview();
        }
    }

    /// Trabalho comum à janela e ao segundo plano. Devolve quanto falta para
    /// a próxima consulta.
    pub fn background(&mut self, every: Duration) -> Duration {
        while let Ok(event) = self.events.try_recv() {
            self.handle(event);
        }
        for event in self.desktop.events() {
            match event {
                // Com a janela aberta e à vista, o clique a esconde.
                TrayEvent::Toggle if self.visible && self.focused => self.hide = true,
                TrayEvent::Toggle | TrayEvent::Show | TrayEvent::Menu("mostrar") => self.show = true,
                TrayEvent::Menu("esconder") => self.hide = true,
                TrayEvent::Menu("sair") => self.quit = true,
                _ => {}
            }
        }
        self.ending = self.ending || self.session.ending(self.headless);
        self.renew();
        // Logo depois de ligar, o Agent leva alguns segundos para ler a conta.
        let waiting = self.overview.as_ref().is_some_and(|o| o.account.is_none());
        let every = if waiting { every.min(REFRESH_WAITING) } else { every };
        let left = self.asked.map_or(Duration::ZERO, |t| every.saturating_sub(t.elapsed()));
        if left.is_zero() {
            self.ask();
            return every;
        }
        left
    }

    fn go(&mut self, section: Section, ctx: &egui::Context) {
        if section != self.section {
            self.account.forget(Some(ctx));
            self.settings.leave();
        }
        self.section = section;
        if section == Section::Domains {
            self.domains.reload(&self.service);
        }
        if matches!(section, Section::Situation | Section::Settings) {
            self.situation.enter();
            self.certificates.refresh();
        }
    }

    // ------------------------------------------------------------- desenho

    /// Conteúdo da janela, sem os contornos dela.
    pub fn draw(&mut self, ui: &mut Ui) {
        title_bar::show(ui);
        let pressed = |key| ui.ctx().input_mut(|i| i.consume_key(Modifiers::CTRL, key));
        let light = self.overview.as_ref().is_some_and(Overview::light);
        let keys = [Key::Num1, Key::Num2, Key::Num3, Key::Num4, Key::Num5];
        let shortcut =
            keys.into_iter().zip(sidebar::sections(light)).find(|(key, _)| pressed(*key)).map(|(_, s)| s.2);
        let mut next = None;
        let picture = self.mascot.get_or_insert_with(|| widgets::load_mascot(ui.ctx(), MASCOT)).clone();
        let colors = tokens(ui.ctx()).colors.clone();
        let radius = title_bar::corner(ui.ctx());
        let online = self.down.is_none();

        let left = CornerRadius { nw: 0, ne: 0, sw: radius, se: 0 };
        let clicked = egui::Panel::left("telas")
            .exact_size(sidebar::WIDTH)
            .resizable(false)
            .frame(Frame::new().fill(colors.sidebar.background).corner_radius(left))
            .show(ui, |ui| sidebar::show(ui, self.section, &picture, online, light))
            .inner;
        let right = CornerRadius { nw: 0, ne: 0, sw: 0, se: radius };
        let frame = Frame::new().fill(colors.background).corner_radius(right);
        let mut panel = false;
        egui::CentralPanel::default().frame(frame).show(ui, |ui| match (&self.down, &self.overview) {
            (Some(_), _) if self.settings.restarting() => settings::restarting_page(ui),
            (Some(_), _) if self.starting => waiting(
                ui,
                "Abrindo o BuscaLogo Agent…",
                "Costuma levar até meio minuto. Esta tela muda sozinha.",
            ),
            (Some(e), _) => {
                // O BuscaLogo DNS volta sozinho: abrir o Agent no lugar dele não é o que a pessoa quer.
                let can_start = *e == ApiError::Offline && !light && self.service.daemon.kind().is_some();
                let problem = self.start_error.as_deref();
                if unavailable(ui, e, &picture, self.asking, can_start, light, problem) {
                    if can_start {
                        self.start();
                    } else {
                        self.ask();
                    }
                }
            }
            (None, None) => waiting(ui, "Procurando o Agent…", ""),
            (None, Some(o)) if self.section == Section::Home => {
                let tray = self.desktop.has_tray();
                let out = home::show(ui, o, &picture, tray, self.service.daemon.ours(), &mut self.config);
                panel |= out.open_panel;
                next = out.open_account.then_some(Section::Account);
                next = next.or(out.open_settings.then_some(Section::Settings));
                if out.save_config {
                    theme::apply(ui.ctx(), self.config.appearance);
                    self.store.save(&self.config);
                }
            }
            (None, Some(o)) if self.section == Section::Account => {
                let out = self.account.show(
                    ui,
                    o.account.as_ref(),
                    o.account_stuck,
                    &self.service,
                    &mut self.config,
                );
                panel |= out.open_panel;
                if out.save_config {
                    self.store.save(&self.config);
                }
            }
            (None, Some(o)) if self.section == Section::Situation => {
                let leave = self.situation.show(ui, o, &mut self.certificates, &self.service);
                panel |= leave.panel;
                next = leave.settings.then_some(Section::Settings);
            }
            (None, Some(o)) if self.section == Section::Settings => {
                panel |= self.settings.show(ui, o, &mut self.certificates, &self.service);
            }
            (None, Some(o)) => {
                let key = o.account.as_ref().map(|a| a.key).unwrap_or_default();
                let leave = self.domains.show(ui, key, o.status.registry_site(), &self.service);
                panel |= leave.panel;
                next = leave.account.then_some(Section::Account);
                next = next.or(leave.settings.then_some(Section::Settings));
            }
        });
        match clicked {
            Some(Clicked::Section(section)) => next = Some(section),
            Some(Clicked::Panel) => panel = true,
            None => {}
        }
        if let Some(section) = shortcut.or(next) {
            self.go(section, ui.ctx());
        }
        if panel {
            widgets::open(ui, format!("{}/", self.service.panel_url()));
        }
    }
}

fn waiting(ui: &mut Ui, text: &str, detail: &str) {
    ui.vertical_centered(|ui| {
        ui.add_space(ui.available_height() * 0.4);
        ui.add(Progress::new().label(text));
        ui.add_space(8.0);
        widgets::muted(ui, text);
        if !detail.is_empty() {
            widgets::hint(ui, detail);
        }
    });
}

/// O Agent não responde. `true` se a pessoa pediu para abri-lo, ou para tentar
/// de novo se a janela não sabe abri-lo.
fn unavailable(
    ui: &mut Ui,
    e: &ApiError,
    picture: &TextureHandle,
    asking: bool,
    can_start: bool,
    light: bool,
    problem: Option<&str>,
) -> bool {
    let (title, text) = if light && *e == ApiError::Offline {
        (
            "O BuscaLogo DNS não está em execução",
            "Sem ele, os sites .bl e .lo não abrem. Se ele estiver se atualizando, volta em cerca de um \
             minuto. Se não voltar, reinicie o computador."
                .to_owned(),
        )
    } else if light {
        ("O BuscaLogo DNS não respondeu como esperado", e.to_string())
    } else if *e == ApiError::Offline {
        (
            "O Agent não está em execução",
            "Esta janela funciona junto com o BuscaLogo Agent, que trabalha em segundo plano. \
             Sem ele, os sites .bl e .lo não abrem."
                .to_owned(),
        )
    } else {
        ("O Agent não respondeu como esperado", e.to_string())
    };
    let color = tokens(ui.ctx()).colors.muted_foreground;
    ui.vertical_centered(|ui| {
        ui.set_max_width(460.0);
        ui.add_space(ui.available_height() * 0.22);
        widgets::mascot(ui, picture, MASCOT);
        ui.add_space(14.0);
        ui.add(Label::new(title).font(TextRole::Title).align(egui::Align::Center));
        ui.add_space(4.0);
        ui.add(Label::new(text).color(color).align(egui::Align::Center));
        ui.add_space(14.0);
        if let Some(problem) = problem {
            ui.add(Alert::error(problem));
            ui.add_space(10.0);
        }
        let retry = if can_start {
            ui.add(Button::primary("Abrir o Agent")).clicked()
        } else {
            ui.add(Button::primary("Tentar de novo").loading(asking).disabled(asking)).clicked()
        };
        ui.add_space(8.0);
        ui.add(
            Label::new("A tela também se atualiza sozinha.")
                .font(TextRole::Subheadline)
                .color(color)
                .align(egui::Align::Center),
        );
        retry
    })
    .inner
}

impl Resident for App {
    fn closed(&self) -> Closed {
        if self.hide && !self.quit && !self.leaving() { Closed::Hide } else { Closed::Quit }
    }

    fn window_gone(&mut self) {
        self.hide = false;
        self.show = false;
        self.visible = false;
        self.focused = false;
        // A textura era da janela que fechou.
        self.mascot = None;
        self.account.forget(None);
        crate::memory::release();
    }

    fn start_hidden(&mut self) -> bool {
        // O ícone leva um instante para aparecer; sem ele, só a janela serve.
        (0..30).any(|_| {
            let shown = self.desktop.has_tray();
            if !shown {
                std::thread::sleep(Duration::from_millis(100));
            }
            shown
        })
    }

    fn headless_frame(&mut self, _ctx: &egui::Context) -> Headless {
        self.headless = true;
        let left = self.background(REFRESH_HIDDEN);
        self.hide = false;
        if self.quit || self.leaving() {
            Headless::Quit
        } else if std::mem::take(&mut self.show) {
            // Dados frescos ao reabrir.
            self.ask();
            Headless::Show
        } else {
            Headless::WaitFor(left)
        }
    }

    fn shutdown(&mut self) {
        // Só com "Sair": fechar a janela, mesmo sem bandeja, deixa a rede ativa.
        if self.quit {
            self.service.stop_daemon();
            if let Some(relaunch) = &self.relaunch {
                relaunch.take();
            }
        }
        self.store.save(&self.config);
        self.store.flush();
        self.session.done();
    }
}

/// A janela, que segura o app enquanto existe.
pub struct Window {
    app: Held<App>,
    placed: bool,
}

impl Window {
    pub fn new(ctx: &egui::Context, app: Held<App>) -> Self {
        setup(ctx, app.config.appearance);
        Self { app, placed: false }
    }
}

/// Prepara o tema e as fontes de um contexto novo.
pub fn setup(ctx: &egui::Context, appearance: Appearance) {
    theme::setup(ctx);
    theme::apply(ctx, appearance);
}

impl eframe::App for Window {
    /// Roda também com a janela minimizada ou coberta, quando `ui` não roda.
    fn logic(&mut self, ctx: &egui::Context, frame: &mut eframe::Frame) {
        if !std::mem::replace(&mut self.placed, true) {
            fastframe_shell::window::recover_offscreen(ctx, frame);
            // Reaberta pela bandeja, no Windows, ela viria sem o foco.
            ctx.send_viewport_cmd(ViewportCommand::Focus);
        } else {
            // O quadro anterior já foi para a tela.
            #[cfg(target_os = "linux")]
            crate::opening::finished();
        }
        let app = &mut *self.app;
        let (visible, focused, close) = ctx.input(|i| {
            let v = i.viewport();
            (v.visible() != Some(false), v.focused.unwrap_or(false), v.close_requested())
        });
        app.headless = false;
        app.visible = visible;
        app.focused = focused;
        let left = app.background(if visible { REFRESH } else { REFRESH_HIDDEN });
        ctx.request_repaint_after(left);

        let WindowState { size, position, maximized } = app.config.window;
        let mut geometry = Geometry { size, position, maximized };
        if geometry.remember(ctx) {
            let Geometry { size, position, maximized } = geometry;
            app.config.window = WindowState { size, position, maximized };
            app.geometry_changed = Some(Instant::now());
        }
        // Só grava quando a janela para de se mover.
        if let Some(since) = app.geometry_changed {
            match Duration::from_secs(1).checked_sub(since.elapsed()) {
                Some(left) => ctx.request_repaint_after(left),
                None => {
                    app.geometry_changed = None;
                    app.store.save(&app.config);
                }
            }
        }

        if std::mem::take(&mut app.show) {
            ctx.send_viewport_cmd(ViewportCommand::Minimized(false));
            ctx.send_viewport_cmd(ViewportCommand::Focus);
        }
        let leave = app.quit || app.leaving();
        if close && !leave && app.config.close_to_tray && app.desktop.has_tray() {
            app.hide = true;
        } else if (leave || app.hide) && !close {
            ctx.send_viewport_cmd(ViewportCommand::Close);
        }
    }

    fn ui(&mut self, ui: &mut Ui, frame: &mut eframe::Frame) {
        self.app.draw(ui);
        title_bar::finish(ui, frame);
    }

    /// Transparente fora dos cantos arredondados.
    fn clear_color(&self, _visuals: &egui::Visuals) -> [f32; 4] {
        [0.0; 4]
    }

    fn auto_save_interval(&self) -> Duration {
        // Nada é guardado pelo eframe.
        Duration::MAX
    }
}
