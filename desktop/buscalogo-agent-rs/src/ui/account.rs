//! Tela "Minha conta": criar, entrar, sair e a cópia de segurança.
//!
//! As senhas saem dos campos no envio, ao trocar de tela e ao fechar a janela.

use egui::Ui;
use egui::text_edit::TextEditState;
use fastframe_ui::{Alert, Button, GroupBox, Input, Label, TextRole, Toggle};

use super::widgets::{Tone, hint, muted, open, page, state};
use crate::api::ApiError;
use crate::api::models::Account;
use crate::config::Config;
use crate::secret::{Backup, PASSWORD_MAX, Password};
use crate::service::{AccountChange, Service};

const FIELD: f32 = 320.0;

#[derive(Default)]
pub struct AccountView {
    username: String,
    password: Password,
    repeat: Password,
    /// Mostrar as senhas digitadas.
    reveal: bool,
    /// Recuperar pela cópia de segurança, em vez de entrar ou criar.
    restoring: bool,
    backup: Option<Backup>,
    /// A pessoa aceitou trocar a conta deste computador.
    replace: bool,
    /// Escolhendo o arquivo na janela do sistema.
    choosing: bool,
    /// Pedindo confirmação para sair.
    leaving: bool,
    /// O navegador já foi aberto para salvar a cópia.
    exported: bool,
    busy: bool,
    error: Option<String>,
    done: Option<&'static str>,
}

#[derive(Default)]
pub struct Output {
    pub open_panel: bool,
    pub save_config: bool,
}

impl AccountView {
    /// Esquece o que foi digitado, inclusive no histórico de "desfazer".
    pub fn forget(&mut self, ctx: Option<&egui::Context>) {
        // O pedido em andamento continua valendo.
        *self = Self { busy: self.busy, choosing: self.choosing, ..Self::default() };
        if let Some(ctx) = ctx {
            ctx.data_mut(|d| d.remove_by_type::<TextEditState>());
        }
    }

    pub fn changed(&mut self, change: AccountChange, result: &Result<Account, ApiError>) {
        self.busy = false;
        match result {
            Err(e) => self.error = Some(e.to_string()),
            Ok(_) => {
                self.forget(None);
                self.done = match change {
                    AccountChange::Created => {
                        Some("Conta criada. Falta guardar a cópia de segurança, logo abaixo.")
                    }
                    AccountChange::Restored => {
                        Some("Conta recuperada. Use a senha nova daqui para a frente.")
                    }
                    AccountChange::SignedOut => Some("Você saiu da conta."),
                    AccountChange::SignedIn => None,
                };
            }
        }
    }

    pub fn backup_chosen(&mut self, chosen: Option<Result<Backup, &'static str>>) {
        self.choosing = false;
        // Chegou depois de a pessoa sair da tela: descarta a chave.
        if !self.restoring {
            return;
        }
        match chosen {
            None => {}
            Some(Ok(backup)) => {
                self.backup = Some(backup);
                self.error = None;
            }
            Some(Err(e)) => {
                self.backup = None;
                self.error = Some(e.to_owned());
            }
        }
    }

    pub fn show(
        &mut self,
        ui: &mut Ui,
        account: Option<&Account>,
        service: &Service,
        config: &mut Config,
    ) -> Output {
        let mut out = Output::default();
        page(ui, "conta", |ui| {
            ui.add(Label::new("Minha conta").font(TextRole::LargeTitle));
            if let Some(text) = self.done {
                ui.add(Alert::success(text));
                ui.add_space(4.0);
            }
            match account {
                None => {
                    state(
                        ui,
                        Tone::Attention,
                        "Não foi possível conferir a conta. A tela tenta de novo sozinha.",
                    );
                }
                Some(a) if a.account_disabled => {
                    ui.add(Label::new("Este computador não precisa de conta").font(TextRole::Title3));
                    muted(
                        ui,
                        "O BuscaLogo DNS funciona sem ela. Os seus domínios e o código de recuperação ficam no painel completo.",
                    );
                    ui.add_space(6.0);
                    out.open_panel = ui.add(Button::primary("Abrir o painel completo")).clicked();
                }
                Some(a) if a.logged_in => self.signed_in(ui, a, service, config, &mut out),
                Some(a) if self.restoring => self.restore(ui, a.has_account, service),
                Some(a) if a.has_account => self.sign_in(ui, service),
                Some(_) => self.create(ui, service),
            }
        });
        out
    }

    // -------------------------------------------------------------- campos

    /// Um campo de senha. `true` se a pessoa apertou Enter.
    fn password(ui: &mut Ui, label: &str, value: &mut Password, reveal: bool, busy: bool) -> bool {
        ui.add(Label::new(label));
        let input = Input::new(value.edit())
            .id_salt(label)
            .accessibility_label(label)
            .char_limit(PASSWORD_MAX)
            .width(FIELD)
            .disabled(busy);
        let input = if reveal { input } else { input.password() };
        input.show(ui).submitted
    }

    fn username(&mut self, ui: &mut Ui) {
        ui.add(Label::new("Nome de usuário"));
        let input = Input::new(&mut self.username)
            .id_salt("usuario")
            .accessibility_label("Nome de usuário")
            .char_limit(64)
            .width(FIELD);
        ui.add(input.disabled(self.busy));
    }

    /// Senha nova, duas vezes.
    fn new_password(&mut self, ui: &mut Ui) -> bool {
        Self::password(ui, "Senha nova", &mut self.password, self.reveal, self.busy);
        hint(ui, "Pelo menos 6 letras ou números.");
        let enter = Self::password(ui, "Repita a senha", &mut self.repeat, self.reveal, self.busy);
        ui.add(Toggle::new(&mut self.reveal, "Mostrar a senha"));
        enter
    }

    fn new_password_problem(&self) -> Option<&'static str> {
        if let Some(problem) = self.password.problem() {
            return Some(problem);
        }
        (self.password.get() != self.repeat.get()).then_some("As duas senhas estão diferentes.")
    }

    fn problem(&self, ui: &mut Ui) {
        if let Some(e) = &self.error {
            state(ui, Tone::Bad, e);
        }
    }

    /// Envia: a senha sai dos campos agora, não quando a resposta chegar.
    fn send(&mut self, ui: &Ui) -> Password {
        let password = self.password.take();
        self.repeat = Password::default();
        self.reveal = false;
        self.busy = true;
        self.error = None;
        self.done = None;
        ui.ctx().data_mut(|d| d.remove_by_type::<TextEditState>());
        password
    }

    // --------------------------------------------------------------- telas

    fn create(&mut self, ui: &mut Ui, service: &Service) {
        muted(ui, "Com uma conta você registra domínios .bl e .lo. Ela fica só neste computador.");
        ui.add_space(6.0);
        let mut send = false;
        GroupBox::new().fill().show(ui, |ui| {
            ui.spacing_mut().item_spacing.y = 8.0;
            ui.add(Label::new("Criar minha conta").font(TextRole::Title3));
            self.username(ui);
            hint(ui, "Letras sem acento, números, ponto, hífen e sublinhado.");
            let enter = self.new_password(ui);
            self.problem(ui);
            ui.add_space(4.0);
            let button = Button::primary("Criar conta").loading(self.busy).disabled(self.busy);
            send = (ui.add(button).clicked() || enter) && !self.busy;
        });
        if send {
            let username = self.username.trim().to_lowercase();
            match username_problem(&username).or_else(|| self.new_password_problem()) {
                Some(problem) => self.error = Some(problem.to_owned()),
                None => service.create_account(username, self.send(ui)),
            }
        }
        ui.add_space(10.0);
        ui.add(Label::new("Já tem uma conta em outro computador?").font(TextRole::Headline));
        hint(ui, "Traga a conta e os domínios com o arquivo da cópia de segurança.");
        self.restore_button(ui, "Usar a cópia de segurança");
    }

    fn sign_in(&mut self, ui: &mut Ui, service: &Service) {
        muted(ui, "Entre para registrar e administrar seus domínios.");
        ui.add_space(6.0);
        let mut send = false;
        GroupBox::new().fill().show(ui, |ui| {
            ui.spacing_mut().item_spacing.y = 8.0;
            ui.add(Label::new("Entrar").font(TextRole::Title3));
            self.username(ui);
            let enter = Self::password(ui, "Senha", &mut self.password, self.reveal, self.busy);
            ui.add(Toggle::new(&mut self.reveal, "Mostrar a senha"));
            self.problem(ui);
            ui.add_space(4.0);
            let button = Button::primary("Entrar na conta").loading(self.busy).disabled(self.busy);
            send = (ui.add(button).clicked() || enter) && !self.busy;
        });
        if send {
            let username = self.username.trim().to_lowercase();
            if username.is_empty() || self.password.get().is_empty() {
                self.error = Some("Preencha o nome de usuário e a senha.".to_owned());
            } else {
                service.sign_in(username, self.send(ui));
            }
        }
        ui.add_space(10.0);
        ui.add(Label::new("Esqueceu a senha?").font(TextRole::Headline));
        hint(ui, "Com o arquivo da cópia de segurança você escolhe uma senha nova.");
        self.restore_button(ui, "Usar a cópia de segurança");
    }

    fn restore_button(&mut self, ui: &mut Ui, label: &str) {
        if ui.add(Button::new(label).disabled(self.busy)).clicked() {
            self.forget(Some(ui.ctx()));
            self.restoring = true;
        }
    }

    fn restore(&mut self, ui: &mut Ui, has_account: bool, service: &Service) {
        // Também dá para soltar o arquivo na janela.
        let dropped = ui.input(|i| i.raw.dropped_files.first().map(|f| f.path().to_path_buf()));
        if let Some(path) = dropped.filter(|_| !self.busy) {
            service.read_backup(path);
        }
        if ui.add(Button::ghost("← Voltar").small().disabled(self.busy)).clicked() {
            self.forget(Some(ui.ctx()));
            return;
        }
        let mut send = false;
        GroupBox::new().fill().show(ui, |ui| {
            ui.spacing_mut().item_spacing.y = 8.0;
            ui.add(Label::new("Recuperar a conta").font(TextRole::Title3));
            muted(
                ui,
                "O nome do arquivo começa com buscalogo-backup. Você também pode soltá-lo nesta janela.",
            );
            ui.horizontal(|ui| {
                ui.set_min_height(36.0);
                let label =
                    if self.backup.is_some() { "Escolher outro arquivo" } else { "Escolher o arquivo" };
                let button = Button::new(label).loading(self.choosing).disabled(self.choosing || self.busy);
                if ui.add(button).clicked() {
                    self.choosing = true;
                    service.choose_backup();
                }
                if let Some(backup) = &self.backup {
                    state(ui, Tone::Good, &format!("Conta {}", backup.username()));
                }
            });
            let mut enter = false;
            if self.backup.is_some() {
                enter = self.new_password(ui);
                if has_account {
                    ui.add_space(4.0);
                    ui.add(Alert::warning(
                        "Este computador já tem uma conta. Se a do arquivo for outra, a que está aqui \
                         só volta com a cópia de segurança dela.",
                    ));
                    let agree = Toggle::new(&mut self.replace, "Entendi, pode usar a conta do arquivo");
                    ui.add(agree.disabled(self.busy));
                }
            }
            self.problem(ui);
            ui.add_space(4.0);
            let ready = self.backup.is_some() && (self.replace || !has_account) && !self.busy;
            let button = Button::primary("Recuperar a conta").loading(self.busy).disabled(!ready);
            send = (ui.add(button).clicked() || enter) && ready;
        });
        if send {
            if let Some(problem) = self.new_password_problem() {
                self.error = Some(problem.to_owned());
            } else if let Some(backup) = self.backup.take() {
                let replace = std::mem::take(&mut self.replace);
                service.restore(backup, self.send(ui), replace);
            }
        }
    }

    fn signed_in(
        &mut self,
        ui: &mut Ui,
        account: &Account,
        service: &Service,
        config: &mut Config,
        out: &mut Output,
    ) {
        let user = &account.user;
        state(ui, Tone::Good, &format!("Você entrou como {}", user.username));
        ui.add_space(8.0);

        let kept = !user.public_key.is_empty() && config.backup_kept == user.public_key;
        GroupBox::new().fill().show(ui, |ui| {
            ui.spacing_mut().item_spacing.y = 8.0;
            ui.add(Label::new("Cópia de segurança").font(TextRole::Title3));
            muted(ui, "É um arquivo com a chave dos seus domínios. Sem ele, se este computador quebrar, os domínios se perdem.");
            if kept {
                state(ui, Tone::Good, "Você disse que já guardou a cópia desta conta.");
            }
            let label = if kept { "Salvar outra cópia" } else { "Salvar a cópia de segurança" };
            let button = if kept || self.exported { Button::new(label) } else { Button::primary(label) };
            if ui.add(button).clicked() {
                // O navegador baixa o arquivo direto do Agent: a chave não
                // passa por este app.
                open(ui, format!("{}/api/account/export", service.panel_url()));
                self.exported = true;
            }
            if self.exported {
                muted(
                    ui,
                    "O navegador salvou o arquivo, em geral na pasta Downloads. O nome começa com \
                     buscalogo-backup. Copie-o para um pen drive ou outro lugar seguro.",
                );
                if !kept && ui.add(Button::primary("Já guardei o arquivo")).clicked() {
                    config.backup_kept.clone_from(&user.public_key);
                    out.save_config = true;
                    self.exported = false;
                    self.done = None;
                }
            }
            hint(ui, "Quem tiver esse arquivo pode tomar seus domínios. Não envie a ninguém.");
        });

        ui.add_space(12.0);
        ui.add(Label::new("Sair da conta").font(TextRole::Headline));
        self.problem(ui);
        if !self.leaving {
            hint(ui, "A conta e os domínios continuam guardados neste computador.");
            if ui.add(Button::new("Sair da conta")).clicked() {
                self.leaving = true;
                self.error = None;
            }
            return;
        }
        muted(
            ui,
            "Para entrar de novo você vai precisar da senha. Se não lembra dela, salve antes a cópia de segurança.",
        );
        ui.horizontal(|ui| {
            let button = Button::destructive("Sair agora").loading(self.busy).disabled(self.busy);
            if ui.add(button).clicked() {
                self.busy = true;
                self.error = None;
                service.sign_out();
            }
            if ui.add(Button::ghost("Cancelar").disabled(self.busy)).clicked() {
                self.leaving = false;
            }
        });
    }
}

/// O nome vai para o nome do arquivo da cópia de segurança.
fn username_problem(name: &str) -> Option<&'static str> {
    let valid = |c: char| c.is_ascii_lowercase() || c.is_ascii_digit() || matches!(c, '.' | '-' | '_');
    if !(2..=32).contains(&name.chars().count()) {
        Some("O nome de usuário precisa ter de 2 a 32 letras ou números.")
    } else if !name.chars().all(valid) {
        Some("No nome de usuário, use letras sem acento, números, ponto, hífen e sublinhado.")
    } else {
        None
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn nome_de_usuario() {
        for good in ["ana", "ana.maria", "loja_2", "a-b"] {
            assert!(username_problem(good).is_none(), "{good}");
        }
        for bad in ["", "a", "josé", "ana maria", "a/b", "a\"b", &"a".repeat(33)] {
            assert!(username_problem(bad).is_some(), "{bad}");
        }
    }

    #[test]
    fn sair_da_tela_esquece_o_que_foi_digitado() {
        let mut view = AccountView { password: "segredo".into(), restoring: true, ..Default::default() };
        view.repeat = "segredo".into();
        view.forget(None);
        assert!(view.password.get().is_empty() && view.repeat.get().is_empty() && !view.restoring);
        // O arquivo escolhido depois disso não fica guardado.
        view.backup_chosen(Some(Err("x")));
        assert!(view.backup.is_none() && view.error.is_none());
    }
}
