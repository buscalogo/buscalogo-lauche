//! Formulário "O que abre neste endereço?".

use egui::{Align, Layout, Ui, vec2};
use fastframe_ui::{Alert, Button, GroupBox, Input, Label, Picker, PickerOption, TextRole, picker_styles};

use super::widgets::{Tone, hint, state};
use crate::domains::{
    Choice, Domain, Opens, Portfolio, has_secret, is_local_name, local_port, mesh_address, split_target,
    valid_host, valid_name,
};

/// As opções da pergunta.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
enum Kind {
    Here,
    Lan,
    Same,
    Remote,
    Nothing,
}

pub struct Form {
    /// O endereço em edição, ou `None` para um novo.
    pub host: Option<String>,
    name: String,
    kinds: Vec<Kind>,
    kind: Kind,
    port: String,
    lan: String,
    remote: String,
    twins: Vec<String>,
    twin: String,
    /// Endereços que ficaram fora da lista por terem senha no destino.
    uncopied: Vec<String>,
    /// O destino atual tem uma senha, que não vai para a tela.
    secret: bool,
    /// Portas em que há um programa respondendo.
    /// `None` enquanto procura.
    pub found: Option<Vec<u16>>,
    pub error: Option<String>,
    /// Esperando saber se o programa responde, com o que salvar depois.
    pub checking: Option<(String, Choice)>,
    /// Destino que não respondeu, mas a pessoa pode salvar mesmo assim.
    sure: Option<String>,
    confirm_removal: bool,
    fresh: bool,
}

pub enum Output {
    Idle,
    Cancel,
    /// Salvar a escolha neste endereço.
    Submit(String, Choice),
}

impl Form {
    pub fn new(p: &Portfolio, d: &Domain, host: Option<&str>) -> Self {
        let apex = host == Some(d.name());
        let opens = host.map_or(Opens::Nothing, |h| p.opens(d, h));
        let (twins, uncopied) = p.twins(d, host.unwrap_or_default());
        let mut kinds = vec![Kind::Here, Kind::Lan];
        if !apex && !twins.is_empty() {
            kinds.push(Kind::Same);
        }
        kinds.push(Kind::Remote);
        if apex && opens != Opens::Nothing {
            kinds.push(Kind::Nothing);
        }
        let mut form = Self {
            host: host.map(str::to_owned),
            name: String::new(),
            kind: Kind::Here,
            port: String::new(),
            lan: String::new(),
            remote: String::new(),
            twin: twins.first().cloned().unwrap_or_default(),
            twins,
            uncopied,
            secret: matches!(&opens, Opens::Program(t) if has_secret(t)),
            kinds,
            found: None,
            error: None,
            checking: None,
            sure: None,
            confirm_removal: false,
            fresh: true,
        };
        match opens {
            // Os campos ficam vazios: salvar de novo perderia a senha.
            Opens::Program(target) if has_secret(&target) => {
                if !split_target(&target).is_some_and(|(host, ..)| is_local_name(&host)) {
                    form.kind = Kind::Lan;
                }
            }
            Opens::Program(target) => match local_port(&target) {
                Some(port) => form.port = port.to_string(),
                None => {
                    form.kind = Kind::Lan;
                    form.lan = target.trim_start_matches("http://").to_owned();
                }
            },
            Opens::SameAs(other) if form.twins.contains(&other) => {
                form.kind = Kind::Same;
                form.twin = other;
            }
            Opens::SameAs(other) | Opens::Elsewhere(other) => {
                form.kind = Kind::Remote;
                form.remote = other;
            }
            Opens::Folder | Opens::Nothing => {}
        }
        form
    }

    /// O programa conferido respondeu? Devolve o que salvar.
    pub fn checked(&mut self, target: &str, up: bool) -> Option<(String, Choice)> {
        let is_mine = |c: &(String, Choice)| matches!(&c.1, Choice::Program(t) if t == target);
        let pending = self.checking.take_if(|c| is_mine(c))?;
        if up {
            return Some(pending);
        }
        self.sure = Some(target.to_owned());
        self.error =
            Some("Nada respondeu aí. Veja se o programa está aberto e se o número está certo.".to_owned());
        None
    }

    /// Lê o formulário.
    fn read(&self, p: &Portfolio, d: &Domain) -> Result<(String, Choice), String> {
        let host = match &self.host {
            Some(host) => host.clone(),
            None => {
                let name = self.name.trim().to_lowercase();
                let name = name.strip_suffix(d.name()).map_or(name.as_str(), |n| n.trim_end_matches('.'));
                if !valid_name(name) {
                    return Err("Escreva um nome com letras sem acento, números ou hífen, como loja.".into());
                }
                let host = format!("{name}.{}", d.name());
                if p.hosts(d).contains(&host) {
                    return Err(format!("{host} já existe. Use Mudar na linha dele."));
                }
                host
            }
        };
        let choice = match self.kind {
            Kind::Here => {
                let port = self.port.trim();
                if port.is_empty() || !port.bytes().all(|b| b.is_ascii_digit()) {
                    return Err("Escreva a porta do programa, só com números, como 3000.".into());
                }
                Choice::Program(p.parse_target(port)?)
            }
            Kind::Lan => Choice::Program(p.parse_target(&self.lan)?),
            Kind::Same => Choice::SameAs(self.twin.clone()),
            Kind::Remote => {
                let text = self.remote.trim().to_lowercase();
                let apex = host == d.name();
                match mesh_address(&text) {
                    Some(address) => Choice::Address(address),
                    None if !apex && valid_host(&text) && text != host => Choice::Name(text),
                    None if apex => {
                        return Err(
                            "Escreva o endereço do computador na rede BuscaLogo. Ele começa com 2 ou 3."
                                .into(),
                        );
                    }
                    None => {
                        return Err("Escreva o endereço do computador, que começa com 2 ou 3, ou um nome como musica.bl.".into());
                    }
                }
            }
            Kind::Nothing => Choice::Nothing,
        };
        Ok((host, choice))
    }

    /// `true` se a escolha precisa ser conferida antes de salvar.
    pub fn needs_check(&self, choice: &Choice) -> bool {
        matches!(choice, Choice::Program(t) if self.sure.as_ref() != Some(t))
    }

    pub fn show(&mut self, ui: &mut Ui, p: &Portfolio, d: &Domain, saving: bool) -> Output {
        let busy = saving || self.checking.is_some();
        let mut out = Output::Idle;
        GroupBox::new().fill().show(ui, |ui| {
            ui.spacing_mut().item_spacing.y = 8.0;
            let title = match &self.host {
                Some(host) => format!("O que abre em {host}?"),
                None => "Novo endereço".to_owned(),
            };
            ui.add(Label::new(title).font(TextRole::Title3));
            let mut submitted = false;
            if self.host.is_none() {
                ui.add(Label::new("Nome"));
                let name = Input::new(&mut self.name)
                    .id_salt("nome")
                    .accessibility_label("Nome")
                    .placeholder("loja")
                    .end_text(format!(".{}", d.name()))
                    .width(360.0)
                    .disabled(busy)
                    .show(ui);
                submitted |= name.submitted;
                if std::mem::take(&mut self.fresh) {
                    name.response.request_focus();
                }
                ui.add_space(4.0);
            }
            let before = self.kind;
            let mut picker = Picker::new("abre", &mut self.kind)
                .style(&picker_styles::Radio)
                .label("O que abre")
                .disabled(busy);
            for kind in &self.kinds {
                picker = picker.entry(option(*kind, d.name()));
            }
            ui.add(picker);
            if self.kind != before {
                self.error = None;
                self.sure = None;
            }
            if self.host.as_deref() != Some(d.name()) && !self.uncopied.is_empty() {
                hint(
                    ui,
                    &format!(
                        "Para abrir o mesmo que {}, use o painel completo: o programa tem uma senha, e esta janela não consegue copiá-la.",
                        self.uncopied.join(" ou ")
                    ),
                );
            }
            ui.add_space(4.0);
            if self.secret {
                ui.add(Alert::warning(
                    "O programa atual usa uma senha, que não aparece aqui. Se você salvar outra escolha, ela é \
                     esquecida. Para trocar só o endereço ou a senha, use o painel completo.",
                ));
                ui.add_space(4.0);
            }
            submitted |= self.fields(ui, d, busy);

            match (&self.error, &self.checking) {
                (Some(e), _) => state(ui, Tone::Bad, e),
                (None, Some(_)) => state(ui, Tone::Quiet, "Conferindo se o programa responde…"),
                _ => {}
            }
            ui.add_space(4.0);
            ui.horizontal(|ui| {
                let label = if self.sure.is_some() { "Salvar assim mesmo" } else { "Salvar" };
                submitted |= ui.add(Button::primary(label).loading(busy).disabled(busy)).clicked();
                if ui.add(Button::ghost("Cancelar").disabled(saving)).clicked() {
                    out = Output::Cancel;
                }
                if let Some(host) = self.host.as_ref().filter(|h| *h != d.name()) {
                    let sure = self.confirm_removal;
                    let button = if sure {
                        Button::destructive("Confirmar exclusão")
                    } else {
                        Button::ghost("Excluir endereço")
                    };
                    if ui.add(button.disabled(busy)).clicked() {
                        if sure {
                            out = Output::Submit(host.clone(), Choice::Remove);
                        }
                        self.confirm_removal = !sure;
                    }
                }
            });
            if submitted && !busy {
                self.error = None;
                match self.read(p, d) {
                    Ok((host, choice)) => out = Output::Submit(host, choice),
                    Err(e) => self.error = Some(e),
                }
            }
        });
        out
    }

    /// Os campos da opção escolhida. `true` se a pessoa apertou Enter.
    fn fields(&mut self, ui: &mut Ui, d: &Domain, busy: bool) -> bool {
        const WARNING: &str = "Qualquer pessoa da rede BuscaLogo consegue acessar o que for ligado aqui.";
        let field = |ui: &mut Ui, text: &mut String, label: &str, placeholder: &str, width: f32| {
            ui.add(Label::new(label));
            let input = Input::new(text).id_salt(label).accessibility_label(label);
            input.placeholder(placeholder).width(width).disabled(busy).show(ui)
        };
        let typed = match self.kind {
            Kind::Here => {
                let shown = field(ui, &mut self.port, "Porta do programa", "3000", 160.0);
                hint(ui, "É o número no fim do endereço do programa. Em localhost:3000, é 3000.");
                // Uma linha só, da mesma altura antes e depois da resposta: os botões
                // de baixo não podem sair do lugar no meio de um clique.
                let row = vec2(ui.available_width(), 32.0);
                ui.allocate_ui_with_layout(row, Layout::left_to_right(Align::Center), |ui| {
                    ui.set_min_size(row);
                    let found = self.found.as_deref();
                    hint(
                        ui,
                        match found {
                            None => "Procurando programas abertos…",
                            Some([]) => "Nenhum programa respondeu nas portas mais comuns.",
                            Some(_) => "Respondendo agora:",
                        },
                    );
                    {
                        for port in found.unwrap_or_default().iter().take(6) {
                            if ui.add(Button::new(port.to_string()).small().disabled(busy)).clicked() {
                                self.port = port.to_string();
                                self.error = None;
                                self.sure = None;
                            }
                        }
                    }
                });
                hint(ui, WARNING);
                shown
            }
            Kind::Lan => {
                let shown =
                    field(ui, &mut self.lan, "Endereço e porta do aparelho", "192.168.0.10:3000", 280.0);
                hint(ui, WARNING);
                shown
            }
            Kind::Same => {
                ui.add(Label::new("Abrir o mesmo que"));
                let twins = self.twins.iter().map(|t| (t.clone(), t.clone()));
                let picker = Picker::new("igual", &mut self.twin).items(twins).label("Abrir o mesmo que");
                ui.add(picker.width(320.0).disabled(busy));
                return false;
            }
            Kind::Remote => {
                let apex = self.host.as_deref() == Some(d.name());
                let (label, placeholder) = if apex {
                    ("Endereço do computador", "200:…")
                } else {
                    ("Endereço ou nome do computador", "200:… ou musica.bl")
                };
                let shown = field(ui, &mut self.remote, label, placeholder, 400.0);
                hint(
                    ui,
                    "O endereço aparece na tela Início do BuscaLogo daquele computador e começa com 2 ou 3.",
                );
                shown
            }
            Kind::Nothing => return false,
        };
        if typed.response.changed() {
            self.error = None;
            self.sure = None;
        }
        typed.submitted
    }
}

fn option(kind: Kind, domain: &str) -> PickerOption<'static, Kind> {
    let (label, detail) = match kind {
        Kind::Here => ("Um programa deste computador", "Um site ou sistema que já roda aqui.".to_owned()),
        Kind::Lan => (
            "Um aparelho da minha rede local",
            "Outro computador, câmera ou servidor da casa ou da empresa.".to_owned(),
        ),
        Kind::Same => {
            ("O mesmo que outro endereço", format!("Por exemplo, www.{domain} abrir o mesmo que {domain}."))
        }
        Kind::Remote => (
            "Outro computador da rede BuscaLogo",
            "Quando o site está publicado em outro computador.".to_owned(),
        ),
        Kind::Nothing => ("Nada por enquanto", "O domínio continua seu, só não abre nada.".to_owned()),
    };
    PickerOption::new(kind, label).description(detail)
}
