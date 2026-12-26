//! Tela "Situação": a rede, os certificados dos sites e a versão, só para ver.

use std::time::{SystemTime, UNIX_EPOCH};

use egui::Ui;
use fastframe_ui::{Button, GroupBox, Label, TextRole};

use super::certificates::{Certificates, trust};
use super::settings::{self_update_state, update_state};
use super::widgets::{Tone, hint, muted, page, rule, state};
use crate::api::models::{Certificate, Mesh, SiteEntry};
use crate::service::{Overview, Service};

/// O Agent renova sete dias antes; perto disso, algo não funcionou.
const LATE: i64 = 5;
/// Linhas de uma lista antes de resumir.
const LINES: usize = 12;

#[derive(Default)]
pub struct SituationView {
    copied: bool,
}

/// Para onde a pessoa pediu para ir.
#[derive(Default)]
pub struct Leave {
    pub panel: bool,
    pub settings: bool,
}

impl SituationView {
    /// Ao abrir a tela.
    pub fn enter(&mut self) {
        self.copied = false;
    }

    pub fn show(
        &mut self,
        ui: &mut Ui,
        o: &Overview,
        certificates: &mut Certificates,
        service: &Service,
    ) -> Leave {
        certificates.poll(service);
        let now = SystemTime::now().duration_since(UNIX_EPOCH).unwrap_or_default().as_secs() as i64;
        let mut leave = Leave::default();
        page(ui, "situacao", |ui| {
            ui.add(Label::new("Situação").font(TextRole::LargeTitle));
            muted(ui, "Só para acompanhar. As mudanças são feitas em Ajustes.");
            ui.add_space(6.0);
            section(ui, "Rede BuscaLogo", |ui| self.network(ui, o));
            ui.add_space(8.0);
            section(ui, "Certificados dos sites", |ui| {
                certificates_section(ui, o, certificates, now, &mut leave)
            });
            ui.add_space(8.0);
            section(ui, "Versão", |ui| leave.settings |= version(ui, o, now));
        });
        leave
    }

    fn network(&mut self, ui: &mut Ui, o: &Overview) {
        if !o.status.services.yggdrasil.running() {
            state(ui, Tone::Bad, "A conexão com a rede está parada");
            return;
        }
        let Some(mesh) = o.mesh.as_ref().filter(|m| m.reachable) else {
            state(ui, Tone::Quiet, "A conexão ainda não foi informada");
            return;
        };
        if !mesh.own.address.is_empty() {
            ui.horizontal(|ui| {
                ui.set_min_height(32.0);
                ui.add(Label::new("Endereço deste computador"));
                ui.add(Label::new(mesh.own.address.as_str()).font(TextRole::Headline));
                let label = if self.copied { "Copiado" } else { "Copiar" };
                if ui.add(Button::new(label).small()).clicked() {
                    ui.ctx().copy_text(mesh.own.address.clone());
                    self.copied = true;
                }
            });
            if !o.light() {
                hint(ui, "É ele que se escreve em outro computador para abrir um site publicado aqui.");
            }
        }
        let neighbors = neighbors(mesh);
        if neighbors.is_empty() {
            state(ui, Tone::Attention, "Nenhum vizinho ainda. Veja se a internet está funcionando.");
        } else {
            let count = plural(neighbors.len(), "vizinho conectado", "vizinhos conectados");
            state(ui, Tone::Good, &count);
            hint(ui, "Vizinhos são os computadores que ligam o seu ao resto da rede.");
            for n in neighbors.iter().take(LINES) {
                rule(ui);
                ui.add(Label::new(if n.address.is_empty() { "Endereço não informado" } else { n.address }));
                let mut detail = format!("Conectado há {}", duration(n.uptime as i64));
                if n.links > 1 {
                    detail += &format!(", por {} caminhos", n.links);
                }
                hint(ui, &detail);
            }
            more(ui, neighbors.len());
        }
        let trying = mesh.peers.iter().filter(|p| p.uptime <= 0.0).count();
        if trying > 0 {
            hint(ui, &format!("Sem resposta agora: {}.", plural(trying, "caminho", "caminhos")));
        }
    }
}

fn certificates_section(ui: &mut Ui, o: &Overview, all: &Certificates, now: i64, leave: &mut Leave) {
    muted(ui, "O certificado faz o navegador mostrar o cadeado e abrir o site sem aviso.");
    let Some(c) = &all.known else {
        if all.failed {
            state(ui, Tone::Quiet, "Não foi possível conferir. A tela tenta de novo sozinha.");
        } else {
            state(ui, Tone::Quiet, "Conferindo…");
        }
        return;
    };
    let sites: Vec<&SiteEntry> =
        o.status.config.sites.iter().filter(|s| s.enabled && !factory(s, c)).collect();
    if o.light() {
        // O BuscaLogo DNS não publica sites: só importa em quem o computador confia.
    } else if sites.is_empty() {
        state(ui, Tone::Quiet, "Nenhum site ligado neste computador");
    } else {
        let (tone, text) = validity(c, now);
        state(ui, tone, &text);
        if tone == Tone::Good {
            hint(ui, "O Agent renova sozinho, sete dias antes de vencer.");
        } else {
            leave.panel |= ui.add(Button::new("Ver no painel completo")).clicked();
        }
        // Vencido ou parado, o problema é de todos: a lista só confundiria.
        let sites = if tone == Tone::Bad { Vec::new() } else { sites };
        for site in sites.iter().take(LINES) {
            rule(ui);
            ui.add(Label::new(site.host.as_str()));
            if c.covers(&site.host) {
                state(ui, Tone::Good, "Tem certificado");
            } else {
                state(ui, Tone::Attention, "Sem certificado: o navegador vai avisar");
            }
        }
        more(ui, sites.len());
    }
    // Versões que não informam ficam sem esta parte.
    if let Some((tone, text, detail)) = trust(c, o.status.on_windows()) {
        if !o.light() {
            rule(ui);
        }
        state(ui, tone, text);
        hint(ui, &detail);
        if tone != Tone::Good {
            leave.settings |= ui.add(Button::new("Resolver em Ajustes")).clicked();
        }
    }
}

fn section(ui: &mut Ui, title: &str, add: impl FnOnce(&mut Ui)) {
    ui.add(Label::new(title).font(TextRole::Title3));
    GroupBox::new().outline().show(ui, |ui| {
        ui.spacing_mut().item_spacing.y = 8.0;
        add(ui);
    });
}

fn more(ui: &mut Ui, total: usize) {
    if total > LINES {
        hint(ui, &format!("E mais {}. A lista inteira está no painel completo.", total - LINES));
    }
}

fn version(ui: &mut Ui, o: &Overview, now: i64) -> bool {
    if o.light() {
        ui.add(Label::new(format!("BuscaLogo DNS {}", o.status.version)));
        let (tone, text) = self_update_state(o.self_update.as_ref());
        state(ui, tone, text);
        return false;
    }
    ui.add(Label::new(format!("BuscaLogo Agent {}", o.status.version)));
    let Some(u) = &o.update else {
        state(ui, Tone::Quiet, "Não foi possível verificar atualizações");
        return false;
    };
    let (tone, text) = update_state(u);
    state(ui, tone, &text);
    if u.last_check > 0 {
        hint(ui, &format!("Última verificação há {}.", duration(now - u.last_check / 1000)));
    }
    if !u.available {
        return false;
    }
    ui.add(Button::primary("Instalar em Ajustes")).clicked()
}

/// Um vizinho, com todos os caminhos até ele.
struct Neighbor<'a> {
    address: &'a str,
    /// Segundos do caminho mais antigo.
    uptime: f64,
    links: usize,
}

/// O mesmo computador pode estar ligado por mais de um caminho.
fn neighbors(mesh: &Mesh) -> Vec<Neighbor<'_>> {
    let mut out: Vec<Neighbor> = Vec::new();
    for p in mesh.peers.iter().filter(|p| p.uptime > 0.0) {
        match out.iter_mut().find(|n| !p.address.is_empty() && n.address == p.address) {
            Some(n) => {
                n.uptime = n.uptime.max(p.uptime);
                n.links += 1;
            }
            None => out.push(Neighbor { address: &p.address, uptime: p.uptime, links: 1 }),
        }
    }
    // Os endereços desempatam, para as linhas não trocarem de lugar.
    out.sort_by(|a, b| b.uptime.total_cmp(&a.uptime).then(a.address.cmp(b.address)));
    out
}

/// O certificado em uso, em uma frase.
/// O site que todo Agent novo já traz na configuração. Ele não é da pessoa, que
/// não teria o que fazer com um aviso sobre ele.
fn factory(site: &SiteEntry, c: &Certificate) -> bool {
    site.host == "buscalogo.bl" && site.kind == "static" && !c.covers(&site.host)
}

fn validity(c: &Certificate, now: i64) -> (Tone, String) {
    if c.tls_running == Some(false) {
        return (Tone::Bad, "O acesso com cadeado está parado neste computador".into());
    }
    if !c.leaf_ca_signed {
        return (Tone::Attention, "Falta o certificado do BuscaLogo".into());
    }
    let Some((year, month, day)) = date(&c.leaf_not_after) else {
        return (Tone::Good, "Certificado em ordem".into());
    };
    let left = days(year, month, day) - now.div_euclid(86_400);
    let on = format!("{day:02}/{month:02}/{year}");
    match left {
        ..0 => (Tone::Bad, format!("O certificado venceu em {on}")),
        0..=LATE => (Tone::Attention, format!("O certificado vence em {on} e ainda não foi renovado")),
        _ => (Tone::Good, format!("Certificado válido até {on}")),
    }
}

/// Ano, mês e dia de uma data como `2027-03-25T10:00:00Z`.
fn date(text: &str) -> Option<(i64, i64, i64)> {
    let mut parts = text.split('T').next()?.split('-').map(|p| p.parse::<i64>().ok());
    let (year, month, day) = (parts.next()??, parts.next()??, parts.next()??);
    ((1970..=9999).contains(&year) && (1..=12).contains(&month) && (1..=31).contains(&day))
        .then_some((year, month, day))
}

/// Dias desde 1º de janeiro de 1970.
fn days(year: i64, month: i64, day: i64) -> i64 {
    // O ano começa em março: o dia extra dos bissextos fica no fim.
    let year = if month <= 2 { year - 1 } else { year };
    let month = (month + 9) % 12;
    365 * year + year / 4 - year / 100 + year / 400 + (153 * month + 2) / 5 + day - 1 - 719_468
}

/// "2 horas", arredondado para baixo.
fn duration(seconds: i64) -> String {
    let count = |n: i64, one, many| plural(n as usize, one, many);
    match seconds {
        ..60 => "menos de um minuto".into(),
        60..3_600 => count(seconds / 60, "minuto", "minutos"),
        3_600..86_400 => count(seconds / 3_600, "hora", "horas"),
        _ => count(seconds / 86_400, "dia", "dias"),
    }
}

fn plural(n: usize, one: &str, many: &str) -> String {
    format!("{n} {}", if n == 1 { one } else { many })
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::api::models::MeshPeer;

    #[test]
    fn junta_os_caminhos_do_mesmo_vizinho() {
        let peer = |address: &str, uptime| MeshPeer { address: address.into(), uptime };
        let peers =
            vec![peer("201::1", 60.0), peer("202::2", 90.0), peer("201::1", 7200.0), peer("203::3", 0.0)];
        let mesh = Mesh { peers, ..Default::default() };
        let found: Vec<_> = neighbors(&mesh).iter().map(|n| (n.address, n.uptime as i64, n.links)).collect();
        assert_eq!(found, [("201::1", 7200, 2), ("202::2", 90, 1)]);
        assert_eq!(mesh.connected(), 2);
        // Sem o endereço não dá para saber se é o mesmo.
        let mesh = Mesh { peers: vec![peer("", 1.0), peer("", 2.0)], ..Default::default() };
        assert_eq!((neighbors(&mesh).len(), mesh.connected()), (2, 2));
    }

    #[test]
    fn validade_do_certificado() {
        assert_eq!((days(1970, 1, 1), days(2000, 3, 1), days(2024, 12, 31)), (0, 11_017, 20_088));
        let c = |end: &str| Certificate {
            leaf_ca_signed: true,
            leaf_not_after: end.into(),
            ..Default::default()
        };
        let today = days(2027, 3, 1) * 86_400 + 3_600;
        let tone = |c: &Certificate| validity(c, today).0;
        assert_eq!(
            validity(&c("2027-05-09T10:00:00Z"), today),
            (Tone::Good, "Certificado válido até 09/05/2027".into())
        );
        assert_eq!(tone(&c("2027-03-07T00:00:00Z")), Tone::Good);
        assert_eq!(tone(&c("2027-03-04T00:00:00Z")), Tone::Attention);
        assert_eq!(tone(&c("2027-02-28T00:00:00Z")), Tone::Bad);
        // Uma data ilegível não vira alarme.
        assert_eq!(tone(&c("amanhã")), Tone::Good);
        assert_eq!(tone(&Certificate::default()), Tone::Attention);
        let parado = Certificate { tls_running: Some(false), ..c("2027-05-09T10:00:00Z") };
        assert_eq!(tone(&parado), Tone::Bad);
    }

    #[test]
    fn tempo_em_palavras() {
        let texts = [-5, 59, 60, 3_599, 7_200, 86_400, 900_000].map(duration);
        assert_eq!(
            texts,
            [
                "menos de um minuto",
                "menos de um minuto",
                "1 minuto",
                "59 minutos",
                "2 horas",
                "1 dia",
                "10 dias"
            ]
        );
    }
}
