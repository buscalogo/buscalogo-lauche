//! Tela "Ajustes": o que se liga, instala e atualiza neste computador.

use egui::Ui;
use fastframe_ui::{Alert, Button, GroupBox, Label, Progress, TextRole};

use super::certificates::{Certificates, trust};
use super::widgets::{Tone, hint, muted, open, page, state};
use crate::api::ApiError;
use crate::api::models::{SelfUpdate, Update};
use crate::service::{Outcome, Overview, Service, Setting, UpdateStep};

#[derive(Default)]
pub struct SettingsView {
    /// O ajuste em andamento.
    busy: Option<Setting>,
    /// Resultado do último, mostrado junto dele.
    note: Option<(Setting, Tone, String)>,
    confirm_dns_off: bool,
    confirm_update: bool,
    /// Rolar a tela até a confirmação.
    reveal: bool,
    confirm_stop: bool,
    /// A atualização em andamento.
    updating: Option<UpdateStep>,
    update_note: Option<Result<String, String>>,
}

impl SettingsView {
    /// Ao trocar de tela. O que está em andamento continua.
    pub fn leave(&mut self) {
        self.confirm_dns_off = false;
        self.confirm_update = false;
        self.confirm_stop = false;
        self.note = None;
        if self.updating.is_none() {
            self.update_note = None;
        }
    }

    pub fn changed(&mut self, setting: Setting, result: Result<Outcome, ApiError>) {
        self.busy = None;
        self.confirm_dns_off = false;
        self.confirm_stop = false;
        if (setting, &result) == (Setting::Stop, &Ok(Outcome::Done)) {
            // A janela já mostra que ele não está em execução.
            return;
        }
        let (tone, text) = match result {
            Ok(outcome) => describe(setting, outcome),
            // O pedido pode ter sido feito antes de a resposta se perder.
            Err(ApiError::Offline | ApiError::Timeout) => (
                Tone::Attention,
                "O Agent parou de responder no meio do pedido. Confira aqui se a mudança foi feita.",
            ),
            Err(e) => {
                self.note = Some((setting, Tone::Bad, e.to_string()));
                return;
            }
        };
        self.note = Some((setting, tone, text.to_owned()));
    }

    pub fn update_step(&mut self, step: UpdateStep) {
        match step {
            UpdateStep::Finished(result) => {
                self.updating = None;
                self.update_note = Some(result);
            }
            step => self.updating = Some(step),
        }
    }

    /// O Agent está fora do ar porque está sendo atualizado?
    pub fn restarting(&self) -> bool {
        matches!(self.updating, Some(UpdateStep::Installing | UpdateStep::Restarting))
    }

    /// `true` se a pessoa pediu o painel completo.
    pub fn show(
        &mut self,
        ui: &mut Ui,
        o: &Overview,
        certificates: &mut Certificates,
        service: &Service,
    ) -> bool {
        certificates.poll(service);
        let mut panel = false;
        page(ui, "ajustes", |ui| {
            ui.add(Label::new("Ajustes").font(TextRole::LargeTitle));
            ui.add_space(4.0);
            section(ui, "Abrir sites .bl e .lo neste computador", |ui| self.dns(ui, o, service));
            ui.add_space(8.0);
            section(ui, "Certificado nos navegadores", |ui| self.trust(ui, o, certificates, service));
            // O BuscaLogo DNS já inicia com o computador, se atualiza sozinho e não
            // aceita ser parado por aqui.
            if !o.light() {
                ui.add_space(8.0);
                section(ui, "Iniciar com o computador", |ui| self.autostart(ui, o, service));
                ui.add_space(8.0);
                section(ui, "Atualização", |ui| panel |= self.update(ui, o, service));
                ui.add_space(8.0);
                section(ui, "Parar o Agent", |ui| self.stop(ui, o, service));
            }
        });
        panel
    }

    fn start(&mut self, setting: Setting, service: &Service) {
        self.busy = Some(setting);
        self.note = None;
        service.set(setting);
    }

    /// Um ajuste por vez, e nenhum com o Agent prestes a reiniciar.
    fn blocked(&self) -> bool {
        self.busy.is_some() || self.updating.is_some()
    }

    fn result(&self, ui: &mut Ui, mine: impl Fn(Setting) -> bool) {
        if let Some((_, tone, text)) = self.note.as_ref().filter(|(s, ..)| mine(*s)) {
            ui.add(match tone {
                Tone::Good => Alert::success(text.as_str()),
                Tone::Bad => Alert::error(text.as_str()),
                _ => Alert::warning(text.as_str()),
            });
        }
    }

    fn dns(&mut self, ui: &mut Ui, o: &Overview, service: &Service) {
        let on = o.status.system.uses_buscalogo_dns;
        let busy = matches!(self.busy, Some(Setting::Dns(_)));
        if on && !o.status.services.coredns.running() {
            state(ui, Tone::Bad, "Ativado, mas o serviço que encontra os endereços está parado");
        } else if on {
            state(ui, Tone::Good, "Ativado: o navegador encontra os endereços .bl e .lo");
        } else {
            state(ui, Tone::Attention, "Desativado: os sites .bl e .lo não abrem aqui");
        }
        hint(ui, "Os outros sites da internet abrem normalmente, com ou sem isto.");
        if !on {
            if !o.status.on_windows() {
                hint(ui, "O computador pode pedir a senha de administrador, até duas vezes.");
            }
            let button = Button::primary("Ativar").loading(busy).disabled(self.blocked());
            if ui.add(button).clicked() {
                self.start(Setting::Dns(true), service);
            }
        } else if self.confirm_dns_off {
            muted(ui, "Os sites .bl e .lo deixam de abrir neste computador até você ativar de novo.");
            ui.horizontal(|ui| {
                let button = Button::destructive("Desativar agora").loading(busy).disabled(self.blocked());
                if ui.add(button).clicked() {
                    self.start(Setting::Dns(false), service);
                }
                if ui.add(Button::ghost("Cancelar").disabled(busy)).clicked() {
                    self.confirm_dns_off = false;
                }
            });
        } else if ui.add(Button::new("Desativar").disabled(self.blocked())).clicked() {
            self.confirm_dns_off = true;
            self.note = None;
        }
        self.result(ui, |s| matches!(s, Setting::Dns(_)));
    }

    fn trust(&mut self, ui: &mut Ui, o: &Overview, certificates: &Certificates, service: &Service) {
        muted(ui, "Com o certificado instalado, os sites .bl e .lo abrem com cadeado e sem aviso.");
        let mut done = false;
        match (&certificates.known, certificates.failed) {
            (Some(c), _) => match trust(c, o.status.on_windows()) {
                Some((tone, text, detail)) => {
                    done = tone == Tone::Good;
                    state(ui, tone, text);
                    hint(ui, &detail);
                }
                None => state(ui, Tone::Quiet, "Esta versão não informa quem já confia"),
            },
            (None, true) => {
                state(ui, Tone::Quiet, "Não foi possível conferir. A tela tenta de novo sozinha.");
            }
            (None, false) => {
                state(ui, Tone::Quiet, "Conferindo…");
                // Ocupa a linha que a resposta vai usar: os botões não saem do lugar.
                hint(ui, "Isto leva um instante.");
            }
        }
        let label = if done { "Instalar de novo" } else { "Instalar o certificado" };
        let button = if done { Button::new(label) } else { Button::primary(label) };
        let busy = self.busy == Some(Setting::Trust);
        if ui.add(button.loading(busy).disabled(self.blocked())).clicked() {
            self.start(Setting::Trust, service);
        }
        if busy && !o.status.on_windows() {
            hint(ui, "Se o computador pedir a senha de administrador, escreva-a na janela que abrir.");
        }
        self.result(ui, |s| s == Setting::Trust);
    }

    fn autostart(&mut self, ui: &mut Ui, o: &Overview, service: &Service) {
        if o.status.on_windows() {
            muted(ui, "No Windows, o Agent instalado é um serviço e já inicia com o computador.");
            return;
        }
        let on = o.status.autostart;
        let busy = matches!(self.busy, Some(Setting::Autostart(_)));
        if on {
            state(ui, Tone::Good, "O Agent abre sozinho quando você entra no computador");
        } else {
            state(ui, Tone::Quiet, "O Agent só funciona depois que você o abre");
            hint(ui, "Seus sites ficam fora do ar enquanto ele não estiver aberto.");
        }
        let button = Button::new(if on { "Não iniciar sozinho" } else { "Iniciar com o computador" });
        if ui.add(button.loading(busy).disabled(self.blocked())).clicked() {
            self.start(Setting::Autostart(!on), service);
        }
        self.result(ui, |s| matches!(s, Setting::Autostart(_)));
    }

    fn stop(&mut self, ui: &mut Ui, o: &Overview, service: &Service) {
        muted(ui, "Fechar esta janela não para o Agent: ele continua funcionando sem ela.");
        let busy = self.busy == Some(Setting::Stop);
        if !self.confirm_stop {
            if ui.add(Button::new("Parar o Agent").disabled(self.blocked())).clicked() {
                self.confirm_stop = true;
                self.reveal = true;
                self.note = None;
            }
        } else {
            ui.add(Alert::warning(
                "A rede e os seus sites param neste computador: ninguém consegue abri-los, e os sites .bl \
                 e .lo deixam de abrir aqui. Nada é apagado.",
            ));
            let back = if o.status.on_windows() {
                "Para ligar de novo, use “Abrir o Agent” nesta janela, com a permissão de administrador, ou reinicie o computador."
            } else if o.status.autostart {
                "Ele volta quando você usar “Abrir o Agent” nesta janela ou entrar de novo no computador."
            } else {
                "Ele volta quando você usar “Abrir o Agent” nesta janela."
            };
            muted(ui, back);
            ui.horizontal(|ui| {
                let button = Button::destructive("Parar agora").loading(busy).disabled(self.blocked());
                if ui.add(button).clicked() {
                    self.start(Setting::Stop, service);
                }
                if ui.add(Button::ghost("Cancelar").disabled(busy)).clicked() {
                    self.confirm_stop = false;
                }
            });
            // Em telas baixas, os botões nasceriam fora da vista.
            if std::mem::take(&mut self.reveal) {
                ui.scroll_to_cursor(Some(egui::Align::BOTTOM));
            }
        }
        self.result(ui, |s| s == Setting::Stop);
    }

    fn update(&mut self, ui: &mut Ui, o: &Overview, service: &Service) -> bool {
        ui.add(Label::new(format!("BuscaLogo Agent {}", o.status.version)));
        if let Some(step) = &self.updating {
            progress(ui, step);
            return false;
        }
        let mut panel = false;
        match &o.update {
            None => state(ui, Tone::Quiet, "Não foi possível verificar atualizações"),
            Some(u) => {
                let (tone, text) = update_state(u);
                state(ui, tone, &text);
                if u.available && !u.working() {
                    panel = self.offer(ui, u, &o.status.version, service);
                }
            }
        }
        match &self.update_note {
            Some(Ok(text)) => {
                ui.add(Alert::success(text.as_str()));
            }
            Some(Err(text)) => {
                ui.add(Alert::error(text.as_str()));
            }
            None => {}
        }
        panel
    }

    fn offer(&mut self, ui: &mut Ui, u: &Update, current: &str, service: &Service) -> bool {
        if !u.can_install {
            muted(ui, "Nesta instalação, a versão nova é baixada e instalada à mão.");
            // O endereço vem da resposta: só abre o que é da página do projeto.
            let page = Some(&u.release_url).filter(|u| u.starts_with("https://github.com/"));
            let label = if page.is_some() { "Abrir a página da versão" } else { "Ver no painel completo" };
            let clicked = ui.add(Button::primary(label)).clicked();
            if let (true, Some(page)) = (clicked, page) {
                open(ui, page);
            }
            return clicked && page.is_none();
        }
        if !self.confirm_update {
            if ui.add(Button::primary("Instalar atualização").disabled(self.blocked())).clicked() {
                self.confirm_update = true;
                self.update_note = None;
            }
            return false;
        }
        muted(
            ui,
            "O computador vai pedir a senha de administrador. Depois o Agent reinicia: a rede e os seus \
             sites ficam fora do ar por cerca de um minuto.",
        );
        ui.horizontal(|ui| {
            if ui.add(Button::primary("Instalar agora").disabled(self.blocked())).clicked() {
                self.confirm_update = false;
                self.updating = Some(UpdateStep::Downloading(0));
                service.install_update(current.to_owned());
            }
            if ui.add(Button::ghost("Cancelar")).clicked() {
                self.confirm_update = false;
            }
        });
        false
    }
}

fn section(ui: &mut Ui, title: &str, add: impl FnOnce(&mut Ui)) {
    ui.add(Label::new(title).font(TextRole::Title3));
    GroupBox::new().outline().show(ui, |ui| {
        ui.spacing_mut().item_spacing.y = 8.0;
        ui.set_width(ui.available_width());
        add(ui);
    });
}

fn describe(setting: Setting, outcome: Outcome) -> (Tone, &'static str) {
    match (setting, outcome) {
        (Setting::Dns(true), Outcome::Done) => {
            (Tone::Good, "Pronto. Se um site .bl ou .lo já estava aberto, recarregue a página.")
        }
        (Setting::Dns(true), _) => (
            Tone::Attention,
            "O pedido foi aceito, mas o computador ainda não usa os endereços do BuscaLogo. Tente de novo.",
        ),
        (Setting::Dns(false), Outcome::Done) => {
            (Tone::Good, "Pronto. Os sites .bl e .lo não abrem mais neste computador.")
        }
        (Setting::Dns(false), _) => {
            (Tone::Attention, "O computador ainda usa os endereços do BuscaLogo. Tente de novo.")
        }
        (Setting::Trust, Outcome::Done) => {
            (Tone::Good, "Certificado instalado. Feche os navegadores e abra de novo.")
        }
        (Setting::Trust, Outcome::SystemOnly) => (
            Tone::Attention,
            "O computador já confia, mas não foi possível instalar em todos os navegadores. No Ubuntu e parecidos, \
             instale o programa libnss3-tools e tente de novo.",
        ),
        (Setting::Trust, Outcome::Partial) => (
            Tone::Attention,
            "Só parte foi instalada. Tente de novo e confirme a senha de administrador, se o computador pedir.",
        ),
        (Setting::Autostart(true), Outcome::Done) => {
            (Tone::Good, "Pronto. O Agent vai abrir quando você entrar no computador.")
        }
        (Setting::Autostart(false), Outcome::Done) => {
            (Tone::Good, "Pronto. O Agent não abre mais sozinho; agora ele continua funcionando.")
        }
        (Setting::Autostart(false), _) => (
            Tone::Attention,
            "O programa instalado ainda abre sozinho: esta versão do Agent não consegue desligar isso.",
        ),
        (Setting::Stop, _) => {
            (Tone::Attention, "O Agent continua funcionando. Tente de novo ou reinicie o computador.")
        }
        (Setting::Autostart(true), _) => {
            (Tone::Attention, "O Agent respondeu, mas o ajuste não mudou. Tente de novo.")
        }
    }
}

/// A situação da atualização, em uma frase.
pub fn update_state(u: &Update) -> (Tone, String) {
    match u.state.as_str() {
        "checking" => (Tone::Quiet, "Procurando uma versão nova…".into()),
        "downloading" => (Tone::Quiet, format!("Baixando a versão {}: {}%", u.latest, u.progress)),
        "installing" => (Tone::Quiet, format!("Instalando a versão {}…", u.latest)),
        _ if u.available => (Tone::Attention, format!("A versão {} está disponível", u.latest)),
        "error" => (Tone::Attention, "A última verificação de atualizações falhou".into()),
        // O Agent acabou de abrir.
        _ if u.latest.is_empty() => (Tone::Quiet, "Ainda não procurou uma versão nova".into()),
        _ => (Tone::Good, "Você está na versão mais recente".into()),
    }
}

/// Como o BuscaLogo DNS cuida das próprias atualizações, em uma frase.
pub fn self_update_state(u: Option<&SelfUpdate>) -> (Tone, &'static str) {
    match u {
        None => (Tone::Quiet, "O BuscaLogo DNS não informou sobre atualizações"),
        Some(u) if !u.supported => (Tone::Quiet, "Esta instalação não se atualiza sozinha"),
        Some(u) if matches!(u.state.as_str(), "downloading" | "installing") => {
            (Tone::Quiet, "Está se atualizando. Leva cerca de um minuto")
        }
        Some(u) if !u.enabled => {
            (Tone::Attention, "A atualização automática está desligada. Ligue no painel completo")
        }
        Some(u) if !u.error.is_empty() => {
            (Tone::Attention, "A última verificação de atualizações falhou. Ele tenta de novo sozinho")
        }
        Some(_) => (Tone::Good, "O BuscaLogo DNS se atualiza sozinho"),
    }
}

fn progress(ui: &mut Ui, step: &UpdateStep) {
    let (text, percent) = match step {
        UpdateStep::Downloading(p) => (format!("Baixando a atualização: {p}%"), Some(f32::from(*p))),
        UpdateStep::Installing => {
            ("Instalando. Se o computador pedir a senha de administrador, escreva-a.".into(), None)
        }
        _ => ("O Agent está reiniciando na versão nova…".into(), None),
    };
    muted(ui, &text);
    match percent {
        Some(p) => ui.add(Progress::new().value(p).width(320.0).label("Baixando a atualização")),
        None => ui.add(Progress::new().small().label("Atualizando")),
    };
}

/// No lugar de "O Agent não está em execução", durante a atualização.
pub fn restarting_page(ui: &mut Ui) {
    ui.vertical_centered(|ui| {
        ui.set_max_width(460.0);
        ui.add_space(ui.available_height() * 0.3);
        ui.add(Progress::new().label("Atualizando"));
        ui.add_space(14.0);
        ui.add(Label::new("Atualizando o BuscaLogo Agent").font(TextRole::Title).align(egui::Align::Center));
        ui.add_space(4.0);
        ui.add(
            Label::new("Ele está reiniciando. A rede e os seus sites voltam em cerca de um minuto. Deixe esta janela aberta.")
                .align(egui::Align::Center),
        );
    });
}
