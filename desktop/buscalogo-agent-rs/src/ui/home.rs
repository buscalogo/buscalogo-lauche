//! Tela "Início": o que uma pessoa precisa saber em uma olhada.

use egui::{Sense, TextureHandle, Ui, vec2};
use fastframe_ui::{Alert, Button, GroupBox, Icon, Label, Picker, TextRole, Toggle, picker_styles, tokens};

use super::widgets::{Tone, column, hint, mascot, muted, page, rule, state};
use crate::api::models::KeyState;
use crate::config::{Appearance, Config};
use crate::service::Overview;

/// A situação da rede e do DNS, em uma frase.
pub struct Summary {
    pub tone: Tone,
    pub title: &'static str,
    pub text: &'static str,
}

/// Uma linha do resumo.
struct Fact {
    icon: Icon,
    label: &'static str,
    tone: Tone,
    value: String,
    detail: String,
}

/// A rede, do ponto de vista da pessoa.
#[derive(Clone, Copy, PartialEq)]
enum Network {
    Stopped,
    Connecting,
    Connected(usize),
    Unknown,
}

fn network(o: &Overview) -> Network {
    if !o.status.services.yggdrasil.running() {
        return Network::Stopped;
    }
    match &o.mesh {
        None => Network::Unknown,
        Some(m) if m.reachable && !m.own.address.is_empty() && m.connected() > 0 => {
            Network::Connected(m.connected())
        }
        Some(_) => Network::Connecting,
    }
}

pub fn summary(o: &Overview) -> Summary {
    let new = |tone, title, text| Summary { tone, title, text };
    let dns_on = o.status.services.coredns.running();
    match network(o) {
        Network::Stopped => new(
            Tone::Bad,
            "Você está fora da rede",
            "A conexão com a rede BuscaLogo está parada. Abra o painel completo para ligá-la de novo.",
        ),
        Network::Connecting => new(
            Tone::Attention,
            "Conectando…",
            "Se demorar mais de um minuto, veja se a sua internet está funcionando.",
        ),
        _ if !dns_on => new(
            Tone::Bad,
            "Os sites .bl e .lo não vão abrir",
            "O serviço que encontra os endereços está parado. Abra o painel completo para ligá-lo de novo.",
        ),
        _ if !o.status.system.uses_buscalogo_dns => new(
            Tone::Attention,
            "Falta um ajuste",
            "Este computador ainda não usa o DNS do BuscaLogo. Ative em Ajustes.",
        ),
        Network::Unknown => new(
            Tone::Attention,
            "Não foi possível conferir a rede",
            "O programa está em execução, mas não informou a conexão. Esta tela tenta de novo sozinha.",
        ),
        Network::Connected(_) => new(
            Tone::Good,
            "Tudo funcionando",
            "Você já pode abrir os sites da rede BuscaLogo no seu navegador.",
        ),
    }
}

fn facts(o: &Overview, config: &Config) -> Vec<Fact> {
    let address = o.mesh.as_ref().map(|m| m.own.address.as_str()).unwrap_or_default();
    let (tone, value, detail) = match network(o) {
        Network::Stopped => (Tone::Bad, "Desconectado", String::new()),
        Network::Connecting => (Tone::Attention, "Conectando…", "Nenhum vizinho ainda".to_owned()),
        Network::Unknown => (Tone::Quiet, "Sem informação", String::new()),
        Network::Connected(1) => (Tone::Good, "Conectado", "1 vizinho na rede".to_owned()),
        Network::Connected(n) => (Tone::Good, "Conectado", format!("{n} vizinhos na rede")),
    };
    let detail = match (detail.is_empty(), address.is_empty()) {
        (_, true) => detail,
        (true, false) => format!("Endereço deste computador: {address}"),
        (false, false) => format!("{detail}. Endereço deste computador: {address}"),
    };
    let mesh = Fact { icon: Icon::Globe, label: "Rede BuscaLogo", tone, value: value.into(), detail };

    let (tone, value, detail) =
        match (o.status.services.coredns.running(), o.status.system.uses_buscalogo_dns) {
            (false, _) => (Tone::Bad, "Parado", "Os sites .bl e .lo não abrem sem ele"),
            (true, false) => (Tone::Attention, "Desativado", "O computador ainda não usa o DNS do BuscaLogo"),
            (true, true) => (Tone::Good, "Funcionando", "O navegador encontra os endereços .bl e .lo"),
        };
    let dns = Fact { icon: Icon::Search, label: "DNS", tone, value: value.into(), detail: detail.into() };

    if o.light() {
        let (tone, detail) = super::settings::self_update_state(o.self_update.as_ref());
        let value = o.status.version.clone();
        let detail = detail.to_owned();
        return vec![mesh, dns, Fact { icon: Icon::Download, label: "Versão", tone, value, detail }];
    }

    let (tone, value, detail) = match &o.account {
        None if o.account_stuck => (
            Tone::Attention,
            "O banco de dados não abriu".to_owned(),
            "Não quer dizer que a conta foi apagada. Veja o que fazer em Minha conta",
        ),
        None => (
            Tone::Quiet,
            "Tentando de novo…".to_owned(),
            "Não foi possível consultar a conta. Isso não quer dizer que ela foi apagada",
        ),
        Some(a) if a.logged_in && config.backup_kept != a.user.public_key => {
            (Tone::Good, a.user.username.clone(), "Já guardou a cópia de segurança? Veja em Minha conta")
        }
        Some(a) if a.logged_in => {
            (Tone::Good, a.user.username.clone(), "A chave dos seus domínios está neste computador")
        }
        Some(a) if a.key == KeyState::Unregistered => (
            Tone::Attention,
            "Chave sem conta".to_owned(),
            "Há uma chave aqui, mas não a conta dela. Veja em Minha conta",
        ),
        Some(a) if a.key.lost() => {
            (Tone::Bad, "Sem a chave".to_owned(), "Para voltar a usá-la, recupere a conta em Minha conta")
        }
        Some(a) if a.has_account => {
            (Tone::Attention, "Conta fechada".to_owned(), "Entre nela para usar seus domínios")
        }
        Some(_) => (
            Tone::Attention,
            "Nenhuma conta".to_owned(),
            "Crie uma para registrar domínios no site registro.bl",
        ),
    };
    let account = Fact { icon: Icon::User, label: "Sua conta", tone, value, detail: detail.into() };

    let (tone, detail) = match &o.update {
        None => (Tone::Quiet, "Não foi possível verificar atualizações".to_owned()),
        Some(u) => super::settings::update_state(u),
    };
    let version = Fact {
        icon: Icon::Download,
        label: "Versão do Agent",
        tone,
        value: o.status.version.clone(),
        detail,
    };
    vec![mesh, dns, account, version]
}

#[derive(Default)]
pub struct Output {
    pub open_panel: bool,
    pub open_account: bool,
    pub open_settings: bool,
    pub save_config: bool,
}

pub fn show(
    ui: &mut Ui,
    o: &Overview,
    picture: &TextureHandle,
    tray: bool,
    ours: bool,
    config: &mut Config,
) -> Output {
    let mut out = Output::default();
    page(ui, "inicio", |ui| {
        let summary = summary(o);
        ui.horizontal(|ui| {
            mascot(ui, picture, 72.0);
            ui.add_space(12.0);
            ui.vertical(|ui| {
                ui.add_space(8.0);
                ui.add(Label::new(summary.title).font(TextRole::LargeTitle).color(match summary.tone {
                    Tone::Good => tokens(ui.ctx()).colors.foreground,
                    tone => tone.color(ui),
                }));
                muted(ui, summary.text);
            });
        });
        ui.add_space(10.0);

        if let Some(u) = o.update.as_ref().filter(|u| u.available) {
            Alert::warning("A atualização leva poucos minutos.")
                .title(format!("Nova versão {} disponível", u.latest))
                .show_with_actions(ui, |ui| {
                    out.open_settings |= ui.add(Button::primary("Ver a atualização")).clicked();
                });
            ui.add_space(6.0);
        }

        GroupBox::new().outline().show(ui, |ui| {
            ui.spacing_mut().item_spacing.y = 12.0;
            for (i, fact) in facts(o, config).iter().enumerate() {
                if i > 0 {
                    rule(ui);
                }
                row(ui, fact);
            }
        });
        if o.light() {
            ui.add_space(4.0);
            ui.add(
                Alert::new(
                    "Ele abre os sites .bl e .lo, e não precisa de conta. Os domínios são registrados no site registro.bl. \
                     Para publicar sites deste computador, é preciso o BuscaLogo Agent no lugar dele.",
                )
                .title("Este computador usa o BuscaLogo DNS"),
            );
        }
        if let Some(a) = o.account.as_ref().filter(|a| !a.logged_in && !o.light()) {
            ui.add_space(4.0);
            let label = match a {
                a if a.key.unusable() => "Recuperar a conta",
                a if a.has_account => "Entrar na conta",
                _ => "Criar minha conta",
            };
            out.open_account = ui.add(Button::primary(label)).clicked();
        }
        if summary.tone != Tone::Good {
            ui.add_space(4.0);
            if o.status.services.coredns.running() && !o.status.system.uses_buscalogo_dns {
                out.open_settings |= ui.add(Button::primary("Ir para Ajustes")).clicked();
            } else {
                out.open_panel |= ui.add(Button::primary("Abrir o painel completo")).clicked();
            }
        }

        ui.add_space(14.0);
        let detail = if tray {
            "O ícone perto do relógio mostra a situação da rede"
        } else {
            "Este ambiente não mostra ícones perto do relógio: fechar a janela encerra o app"
        };
        let toggle = Toggle::new(&mut config.close_to_tray, "Continuar perto do relógio ao fechar a janela");
        out.save_config = ui.add(toggle.description(detail).disabled(!tray)).changed();
        hint(
            ui,
            match (tray, ours) {
                _ if o.light() => "O BuscaLogo DNS continua funcionando com a janela fechada.",
                (true, true) => {
                    "O Agent continua funcionando com a janela fechada. “Sair”, no ícone perto do relógio, fecha a janela e para o Agent."
                }
                (true, false) => {
                    "Não foi esta janela que abriu o Agent: “Sair”, no ícone perto do relógio, fecha só a janela. Para pará-lo, use Ajustes."
                }
                (false, _) => {
                    "O Agent continua funcionando mesmo com esta janela fechada. Para pará-lo, use Ajustes."
                }
            },
        );
        ui.add_space(6.0);
        ui.horizontal(|ui| {
            ui.set_min_height(36.0);
            ui.add(Label::new("Aparência"));
            let picker = Picker::new("aparencia", &mut config.appearance)
                .item(Appearance::Sistema, "Sistema")
                .item(Appearance::Claro, "Clara")
                .item(Appearance::Escuro, "Escura");
            out.save_config |= ui.add(picker.style(&picker_styles::Segmented).label("Aparência")).changed();
        });
    });
    out
}

fn row(ui: &mut Ui, fact: &Fact) {
    const ICON: f32 = 20.0;
    const LABEL: f32 = 150.0;
    let color = tokens(ui.ctx()).colors.muted_foreground;
    ui.horizontal_top(|ui| {
        let (rect, _) = ui.allocate_exact_size(vec2(ICON, ICON), Sense::hover());
        fact.icon.paint(ui.painter(), rect.shrink(1.0), color);
        ui.add_space(4.0);
        column(ui, LABEL, |ui| ui.add(Label::new(fact.label).font(TextRole::Headline)));
        column(ui, ui.available_width(), |ui| {
            state(ui, fact.tone, &fact.value);
            if !fact.detail.is_empty() {
                hint(ui, &fact.detail);
            }
        });
    });
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::api::models::{Mesh, MeshPeer, MeshSelf, ServiceState};

    fn overview(ygg: &str, dns: &str, system: bool, uptime: f64) -> Overview {
        let mut o = Overview::default();
        o.status.services.yggdrasil = ServiceState { state: ygg.into() };
        o.status.services.coredns = ServiceState { state: dns.into() };
        o.status.system.uses_buscalogo_dns = system;
        o.mesh = Some(Mesh {
            reachable: true,
            own: MeshSelf { address: "205::1".into() },
            peers: vec![MeshPeer { uptime, ..Default::default() }],
        });
        o
    }

    #[test]
    fn resume_a_situacao() {
        let title = |o: &Overview| summary(o).title;
        assert_eq!(title(&overview("running", "running", true, 5.0)), "Tudo funcionando");
        assert_eq!(title(&overview("running", "running", true, 0.0)), "Conectando…");
        assert_eq!(title(&overview("running", "running", false, 5.0)), "Falta um ajuste");
        assert_eq!(title(&overview("running", "stopped", true, 5.0)), "Os sites .bl e .lo não vão abrir");
        assert_eq!(title(&overview("stopped", "running", true, 5.0)), "Você está fora da rede");
        let mut o = overview("running", "running", true, 5.0);
        o.mesh = None;
        assert_eq!(title(&o), "Não foi possível conferir a rede");
    }
}
