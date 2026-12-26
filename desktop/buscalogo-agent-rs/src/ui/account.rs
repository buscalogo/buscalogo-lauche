//! Tela "Minha conta": criar, entrar, sair e a cópia de segurança.
//!
//! As senhas saem dos campos no envio, ao trocar de tela e ao fechar a janela.

use egui::Ui;
use egui::text_edit::TextEditState;
use fastframe_ui::{Alert, Button, GroupBox, Input, Label, TextRole, Toggle};

use super::widgets::{Tone, hint, muted, page, state};
use crate::api::models::{Account, KeyState};
use crate::api::{ApiError, Repair};
use crate::config::Config;
use crate::secret::{Backup, PASSWORD_MAX, Password, Saved};
use crate::service::{AccountChange, Service};

const FIELD: f32 = 320.0;
/// O que a pessoa escreve para criar outra conta no lugar da que está aqui.
const WORD: &str = "TROCAR";
const RESTORE: &str = "Usar a cópia de segurança";

#[derive(Default)]
pub struct AccountView {
    username: String,
    password: Password,
    repeat: Password,
    /// Mostrar as senhas digitadas.
    reveal: bool,
    /// Recuperar pela cópia de segurança, em vez de entrar ou criar.
    restoring: bool,
    /// Criar outra conta no lugar da que não pode ser usada, e a situação da
    /// chave no aviso mostrado.
    starting_over: Option<KeyState>,
    /// A palavra que confirma a troca da conta.
    word: String,
    /// O Agent recusou a entrada por causa da chave: a saída é a cópia.
    key_refused: bool,
    backup: Option<Backup>,
    /// A pessoa aceitou trocar a conta deste computador.
    replace: bool,
    /// Escolhendo o arquivo na janela do sistema.
    choosing: bool,
    /// Pedindo confirmação para sair.
    leaving: bool,
    repairing: bool,
    repaired: Option<Result<Repair, ApiError>>,
    /// Escolhendo onde salvar a cópia, ou salvando.
    saving: bool,
    /// Onde a cópia foi salva; `None` se a pessoa desistiu.
    saved: Option<Option<Result<Saved, String>>>,
    busy: bool,
    error: Option<String>,
    /// Com a situação da conta que o texto supõe: aberta ou não.
    done: Option<(bool, &'static str)>,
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
        *self = Self {
            busy: self.busy,
            choosing: self.choosing,
            saving: self.saving,
            repairing: self.repairing,
            ..Self::default()
        };
        if let Some(ctx) = ctx {
            ctx.data_mut(|d| d.remove_by_type::<TextEditState>());
        }
    }

    pub fn changed(&mut self, change: AccountChange, result: &Result<Account, ApiError>) {
        self.busy = false;
        match result {
            Err(e) => {
                self.key_refused = matches!(e, ApiError::KeyLost(_));
                self.error = Some(e.to_string());
            }
            Ok(_) => {
                self.forget(None);
                self.done = match change {
                    AccountChange::Created => {
                        Some((true, "Conta criada. Falta guardar a cópia de segurança, logo abaixo."))
                    }
                    AccountChange::Restored => {
                        Some((true, "Conta recuperada. Use a senha nova daqui para a frente."))
                    }
                    AccountChange::SignedOut => Some((false, "Você saiu da conta.")),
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

    /// Há algo digitado que se perderia?
    pub fn typing(&self) -> bool {
        !self.username.is_empty() || !self.password.get().is_empty() || self.backup.is_some()
    }

    pub fn repaired(&mut self, result: Result<Repair, ApiError>) {
        self.repairing = false;
        self.repaired = Some(result);
    }

    pub fn backup_saved(&mut self, saved: Option<Result<Saved, String>>) {
        self.saving = false;
        self.saved = Some(saved);
    }

    pub fn show(
        &mut self,
        ui: &mut Ui,
        account: Option<&Account>,
        stuck: bool,
        service: &Service,
        config: &mut Config,
    ) -> Output {
        let mut out = Output::default();
        page(ui, "conta", |ui| {
            ui.add(Label::new("Minha conta").font(TextRole::LargeTitle));
            // A conta mudou por outro motivo: o aviso não vale mais.
            if let Some((open, _)) = self.done
                && account.is_none_or(|a| open != a.logged_in || a.key.unusable())
            {
                self.done = None;
            }
            if let Some((_, text)) = self.done {
                ui.add(Alert::success(text));
                ui.add_space(4.0);
            }
            match account {
                None if stuck && self.restoring => self.restore(ui, None, service),
                None if stuck => self.stuck(ui, service),
                None => {
                    state(ui, Tone::Attention, "Não foi possível consultar a conta. Tentando de novo…");
                    muted(
                        ui,
                        "Isso não quer dizer que a conta foi apagada: logo depois de ligar o computador, o Agent leva alguns segundos para encontrá-la.",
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
                Some(a) if self.restoring => self.restore(ui, Some(a), service),
                // Se a situação mudar com a tela aberta, o aviso lido não vale mais.
                Some(a)
                    if a.key.unusable() && self.starting_over.is_some_and(|k| k.lost() == a.key.lost()) =>
                {
                    self.start_over(ui, a.key, service);
                }
                Some(a) if a.key.unusable() => self.key_lost(ui, a.key),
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
        self.key_refused = false;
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
        self.restore_button(ui, Button::new(RESTORE));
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
            // A senha pode estar certa: o caminho é a cópia, não tentar de novo.
            if self.key_refused {
                self.restore_button(ui, Button::primary(RESTORE));
            }
            ui.add_space(4.0);
            let button = if self.key_refused {
                Button::new("Entrar na conta")
            } else {
                Button::primary("Entrar na conta")
            };
            let button = button.loading(self.busy).disabled(self.busy);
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
        if self.key_refused {
            return;
        }
        ui.add_space(10.0);
        ui.add(Label::new("Esqueceu a senha?").font(TextRole::Headline));
        hint(ui, "Com o arquivo da cópia de segurança você escolhe uma senha nova.");
        self.restore_button(ui, Button::new(RESTORE));
    }

    /// A conta existe, mas não abre com o que está neste computador.
    fn key_lost(&mut self, ui: &mut Ui, key: KeyState) {
        // Voltar a criar outra conta começa do zero, com o aviso certo.
        if self.starting_over.is_some() && !self.busy {
            self.forget(Some(ui.ctx()));
        }
        let title = match key {
            KeyState::Damaged => "A chave da sua conta está danificada",
            KeyState::Foreign => "A chave deste computador é de outra conta",
            KeyState::Unregistered => "Há uma chave sem conta neste computador",
            _ => "A chave da sua conta não está neste computador",
        };
        let text = if key == KeyState::Unregistered {
            "A chave prova de quem são os domínios, mas a conta dela não está cadastrada aqui. Se você tem o \
             arquivo da cópia de segurança, ele é o melhor caminho: traz de volta a conta e os domínios."
        } else {
            "A chave prova que os domínios são seus. Sem a chave certa não dá para entrar, nem com a senha. \
             Seus domínios continuam registrados: para voltar a usá-los, recupere a conta com o arquivo da \
             cópia de segurança."
        };
        GroupBox::new().fill().show(ui, |ui| {
            ui.spacing_mut().item_spacing.y = 8.0;
            ui.add(Label::new(title).font(TextRole::Title3));
            muted(ui, text);
            hint(ui, "O nome dele começa com buscalogo-backup. Procure em Downloads e nos seus pen drives.");
            ui.add_space(4.0);
            self.restore_button(ui, Button::primary(RESTORE));
        });
        ui.add_space(10.0);
        ui.add(Label::new("Não tem a cópia de segurança?").font(TextRole::Headline));
        hint(
            ui,
            if key == KeyState::Unregistered {
                "Você pode criar outra conta, mas ela não recebe os domínios dessa chave."
            } else {
                "Você pode criar outra conta, mas ela não recebe os domínios da anterior."
            },
        );
        if ui.add(Button::new("Não tenho a cópia: criar outra conta").disabled(self.busy)).clicked() {
            self.forget(Some(ui.ctx()));
            self.starting_over = Some(key);
        }
    }

    fn start_over(&mut self, ui: &mut Ui, key: KeyState, service: &Service) {
        if ui.add(Button::ghost("← Voltar").small().disabled(self.busy)).clicked() {
            self.forget(Some(ui.ctx()));
            return;
        }
        let loss = if key == KeyState::Unregistered {
            "A chave que está neste computador deixa de ser usada; o BuscaLogo só guarda uma cópia dela. Se \
             houver domínios ligados a essa chave, eles não passam para a conta nova. O caminho certo para \
             tê-los de volta é a cópia de segurança."
        } else {
            "Os domínios da conta anterior ficam sem dono neste computador. A conta nova não consegue \
             mudá-los nem transferi-los, e os sites deles podem parar de abrir. Eles só voltam com a \
             cópia de segurança da conta anterior."
        };
        let mut send = false;
        GroupBox::new().fill().show(ui, |ui| {
            ui.spacing_mut().item_spacing.y = 8.0;
            ui.add(Label::new("Criar outra conta").font(TextRole::Title3));
            ui.add(Alert::warning(loss).title("O que você perde"));
            ui.add_space(4.0);
            self.username(ui);
            if key.lost() {
                hint(ui, "Pode ser o mesmo de antes.");
            } else {
                hint(ui, "Letras sem acento, números, ponto, hífen e sublinhado.");
            }
            self.new_password(ui);
            ui.add_space(4.0);
            let label = format!("Para confirmar, escreva {WORD}");
            ui.add(Label::new(label.as_str()));
            let input = Input::new(&mut self.word).id_salt("palavra").accessibility_label(label);
            ui.add(input.char_limit(20).width(FIELD).disabled(self.busy));
            self.problem(ui);
            ui.add_space(4.0);
            // Enter não envia: a troca pede o clique, depois da palavra.
            let ready = self.word.trim().to_uppercase() == WORD && !self.busy;
            let button = Button::destructive("Criar outra conta").loading(self.busy).disabled(!ready);
            send = ui.add(button).clicked() && ready;
        });
        if send {
            let username = self.username.trim().to_lowercase();
            match username_problem(&username).or_else(|| self.new_password_problem()) {
                Some(problem) => self.error = Some(problem.to_owned()),
                None => {
                    self.word.clear();
                    service.replace_account(username, self.send(ui), key);
                }
            }
        }
    }

    /// O banco de dados não abre: dá para repará-lo ou recuperar a conta. Criar
    /// outra, não.
    fn stuck(&mut self, ui: &mut Ui, service: &Service) {
        state(ui, Tone::Attention, "O banco de dados em que a conta está guardada não abriu");
        muted(
            ui,
            "Isso não quer dizer que a conta foi apagada. O Agent continua tentando sozinho, mas já passou \
             do tempo normal.",
        );
        ui.add_space(6.0);
        GroupBox::new().fill().show(ui, |ui| {
            ui.spacing_mut().item_spacing.y = 8.0;
            ui.add(Label::new("Reparar o banco de dados").font(TextRole::Title3));
            muted(ui, "Tente isto primeiro. Pode levar até três minutos, e nada é apagado.");
            let button = Button::primary("Reparar banco de dados").loading(self.repairing);
            if ui.add(button.disabled(self.repairing || self.busy)).clicked() {
                self.repairing = true;
                self.repaired = None;
                service.repair_database();
            }
            match &self.repaired {
                None => {}
                Some(Ok(Repair::Done)) => {
                    ui.add(Alert::success("Banco de dados reparado. Procurando a conta…"));
                }
                Some(Ok(Repair::Already)) => {
                    ui.add(Alert::info("O Agent já está reparando o banco de dados. Espere um pouco."));
                }
                Some(Err(ApiError::Timeout | ApiError::Offline)) => {
                    ui.add(Alert::warning(
                        "O Agent parou de responder durante o reparo. Se esta tela não mudar em alguns \
                         minutos, reinicie o computador.",
                    ));
                }
                Some(Err(e)) => {
                    ui.add(Alert::error(format!("O reparo não funcionou. {e}")));
                }
            }
        });
        ui.add_space(6.0);
        ui.add(Label::new("Se o reparo não resolver").font(TextRole::Headline));
        hint(ui, "Com o arquivo da cópia de segurança, dá para recuperar a conta e os domínios.");
        let button = Button::new(RESTORE).disabled(self.repairing);
        self.restore_button(ui, button);
    }

    fn restore_button(&mut self, ui: &mut Ui, button: Button) {
        if ui.add(button.disabled(self.busy)).clicked() {
            self.forget(Some(ui.ctx()));
            self.restoring = true;
        }
    }

    fn restore(&mut self, ui: &mut Ui, account: Option<&Account>, service: &Service) {
        // Sem saber da conta, vale o cuidado de quem tem uma.
        let replaces = account.is_none_or(Account::replaceable);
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
                if replaces {
                    ui.add_space(4.0);
                    ui.add(Alert::warning(if account.is_none() {
                        "Este computador pode já ter uma conta, que o Agent não consegue consultar agora. Se a do \
                         arquivo for outra, a que está aqui só volta com a cópia de segurança dela."
                    } else if account.is_some_and(|a| a.key == KeyState::Unregistered) {
                        "Este computador já tem uma chave. Se a do arquivo for outra, os domínios da que está \
                         aqui só voltam com a cópia de segurança dela."
                    } else {
                        "Este computador já tem uma conta. Se a do arquivo for outra, a que está aqui \
                         só volta com a cópia de segurança dela."
                    }));
                    let agree = Toggle::new(&mut self.replace, "Entendi, pode usar a conta do arquivo");
                    ui.add(agree.disabled(self.busy));
                }
            }
            self.problem(ui);
            ui.add_space(4.0);
            let ready = self.backup.is_some() && (self.replace || !replaces) && !self.busy;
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
            let done = matches!(self.saved, Some(Some(Ok(_))));
            let button = if kept || done { Button::new(label) } else { Button::primary(label) };
            if ui.add(button.loading(self.saving).disabled(self.saving)).clicked() {
                self.saving = true;
                self.saved = None;
                service.save_backup(&user.username);
            }
            match &self.saved {
                None => {}
                Some(None) => {
                    muted(ui, "Nada foi salvo.");
                    hint(ui, "Se nenhuma janela abriu para escolher a pasta, salve pelo painel completo.");
                    out.open_panel |= ui.add(Button::new("Abrir o painel completo")).clicked();
                }
                Some(Some(Err(e))) => {
                    ui.add(Alert::error(e.as_str()));
                }
                Some(Some(Ok(saved))) => {
                    state(ui, Tone::Good, &format!("Cópia salva em {}", saved.place()));
                    if !saved.protected {
                        hint(ui, "Esse disco não protege o arquivo: quem o conectar em outro computador pode ler.");
                    }
                    muted(ui, "Se ela ficou neste computador, copie-a também para um pen drive e guarde-o bem.");
                    if !kept && ui.add(Button::primary("Já guardei o arquivo")).clicked() {
                        config.backup_kept.clone_from(&user.public_key);
                        out.save_config = true;
                        self.saved = None;
                        self.done = None;
                    }
                }
            }
            hint(
                ui,
                "Quem tiver esse arquivo pode tomar seus domínios. Não envie a ninguém e não o deixe em \
                 pastas compartilhadas com outras pessoas.",
            );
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
