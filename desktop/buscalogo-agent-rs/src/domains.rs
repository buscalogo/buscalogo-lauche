//! Os domínios da pessoa: o que cada endereço abre e em que situação está.
//!
//! São as mesmas regras do site registro.bl. Aqui não há rede nem tela.

use std::net::{Ipv6Addr, TcpStream, ToSocketAddrs};
use std::time::Duration;

use crate::api::models::{Account, Certificate, DomainRecord, Https, SiteEntry};
use crate::api::owns;

/// Marca das linhas TXT que guardam subdomínios (`internal/subdominio`).
const TXT_PREFIX: &str = "bl1 ";

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum RecordKind {
    /// Um endereço da rede.
    Address,
    /// Outro nome.
    Alias,
}

/// Um subdomínio.
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct Record {
    /// "www" ou "api.loja", sem o domínio.
    pub name: String,
    pub kind: RecordKind,
    pub value: String,
}

/// Um domínio da pessoa.
#[derive(Clone, Debug, PartialEq)]
pub struct Domain {
    name: String,
    pub addresses: Vec<String>,
    pub records: Vec<Record>,
}

impl Domain {
    pub fn new(source: DomainRecord) -> Self {
        let records = source.txt.iter().filter_map(|line| parse_record(line)).collect();
        Self { name: source.domain, addresses: source.aaaa, records }
    }

    pub fn name(&self) -> &str {
        &self.name
    }

    /// "loja" para "loja.padaria.bl"; vazio para o próprio domínio.
    fn short<'a>(&self, host: &'a str) -> &'a str {
        host.strip_suffix(self.name()).and_then(|h| h.strip_suffix('.')).unwrap_or_default()
    }

    /// Endereços e apelidos de um nome.
    fn values(&self, host: &str) -> Vec<(RecordKind, &str)> {
        if host == self.name() {
            return self.addresses.iter().map(|a| (RecordKind::Address, a.as_str())).collect();
        }
        let short = self.short(host);
        self.records.iter().filter(|r| r.name == short).map(|r| (r.kind, r.value.as_str())).collect()
    }
}

fn parse_record(line: &str) -> Option<Record> {
    let fields: Vec<&str> = line.strip_prefix(TXT_PREFIX)?.split_whitespace().collect();
    let [name, kind, value] = fields[..] else { return None };
    let (kind, value) = match kind {
        "AAAA" => (RecordKind::Address, mesh_address(value)?),
        "ALIAS" if valid_host(value) => (RecordKind::Alias, value.to_owned()),
        _ => return None,
    };
    valid_name(name).then(|| Record { name: name.to_owned(), kind, value })
}

/// Um site publicado neste computador, em um domínio da pessoa.
#[derive(Clone, Debug, PartialEq)]
pub struct Site {
    pub host: String,
    /// `None` para uma pasta publicada.
    pub target: Option<String>,
    pub enabled: bool,
    pub certified: bool,
}

/// Tudo o que a tela "Meus domínios" mostra.
#[derive(Clone, Debug, Default, PartialEq)]
pub struct Portfolio {
    /// Há conta aberta?
    pub signed_in: bool,
    /// Endereço deste computador na rede, ou vazio.
    pub address: String,
    pub domains: Vec<Domain>,
    pub sites: Vec<Site>,
    pub https: Https,
}

/// As respostas da API que formam um [`Portfolio`].
pub struct Sources {
    pub account: Account,
    pub records: Vec<DomainRecord>,
    pub sites: Vec<SiteEntry>,
    pub certificate: Certificate,
    pub address: String,
    pub https: Https,
}

impl Portfolio {
    pub fn new(s: Sources) -> Self {
        let mine = s.records.into_iter().filter(|r| owns(&s.account, r));
        let mut domains: Vec<Domain> = mine.map(Domain::new).collect();
        domains.sort_by(|a, b| a.name().cmp(b.name()));
        let own = |host: &str| domains.iter().any(|d| host == d.name() || !d.short(host).is_empty());
        let sites = s.sites.into_iter().filter_map(|e| {
            let host = e.host.to_lowercase();
            own(&host).then(|| Site {
                target: (e.kind == "proxy").then_some(e.upstream),
                enabled: e.enabled,
                certified: s.certificate.covers(&host),
                host,
            })
        });
        Self {
            signed_in: s.account.logged_in,
            address: s.address,
            sites: sites.collect(),
            domains,
            https: s.https,
        }
    }

    pub fn domain(&self, name: &str) -> Option<&Domain> {
        self.domains.iter().find(|d| d.name() == name)
    }

    pub fn site(&self, host: &str) -> Option<&Site> {
        self.sites.iter().find(|s| s.host == host)
    }

    pub fn is_here(&self, address: &str) -> bool {
        mesh_address(address).is_some_and(|a| Some(a) == mesh_address(&self.address))
    }

    /// O domínio e tudo que existe abaixo dele, venha do DNS ou dos sites.
    pub fn hosts(&self, d: &Domain) -> Vec<String> {
        let mut below: Vec<String> = d.records.iter().map(|r| format!("{}.{}", r.name, d.name())).collect();
        below.extend(self.sites.iter().filter(|s| !d.short(&s.host).is_empty()).map(|s| s.host.clone()));
        below.sort();
        below.dedup();
        below.insert(0, d.name().to_owned());
        below
    }

    /// O nome, seguindo os apelidos do próprio domínio, chega a este computador?
    fn reaches_here(&self, d: &Domain, host: &str) -> bool {
        let hosts = self.hosts(d);
        let (mut queue, mut seen) = (vec![host.to_owned()], Vec::new());
        while let Some(host) = queue.pop() {
            for (kind, value) in d.values(&host) {
                match kind {
                    RecordKind::Address if self.is_here(value) => return true,
                    RecordKind::Alias if hosts.iter().any(|h| h == value) => queue.push(value.to_owned()),
                    _ => {}
                }
            }
            seen.push(host);
            queue.retain(|h| !seen.contains(h));
        }
        false
    }

    pub fn opens(&self, d: &Domain, host: &str) -> Opens {
        let values = d.values(host);
        let site = self.site(host);
        let alias = values.iter().find(|(k, _)| *k == RecordKind::Alias).map(|(_, v)| *v);
        if let Some(alias) = alias
            && (site.is_none() || self.hosts(d).iter().any(|h| h == alias))
        {
            return Opens::SameAs(alias.to_owned());
        }
        match (site, values.first()) {
            (Some(Site { target: Some(target), .. }), _) => Opens::Program(target.clone()),
            (Some(_), _) => Opens::Folder,
            (None, Some((_, first))) if !values.iter().any(|(_, v)| self.is_here(v)) => {
                Opens::Elsewhere((*first).to_owned())
            }
            _ => Opens::Nothing,
        }
    }

    /// `alive`: o programa respondeu? `None` enquanto não se sabe.
    pub fn health(&self, d: &Domain, host: &str, alive: impl Fn(&str) -> Option<bool>) -> Health {
        let Some(site) = self.site(host) else {
            return if self.opens(d, host) == Opens::Nothing { Health::Unused } else { Health::Remote };
        };
        if !site.enabled {
            return Health::Off;
        }
        if !self.reaches_here(d, host) {
            return Health::Astray;
        }
        // Os sites abrem em https: sem ele, o programa responder não adianta.
        match self.https {
            Https::Stopped => return Health::NoHttps,
            Https::Moved => return Health::PortTaken,
            Https::Working | Https::Disabled => {}
        }
        match site.target.as_deref().map(alive) {
            Some(None) => Health::Checking,
            Some(Some(false)) => Health::Down,
            _ if self.https == Https::Disabled => Health::Plain,
            _ if site.certified => Health::Up,
            _ => Health::Uncertified,
        }
    }
}

/// O que abre em um endereço.
#[derive(Clone, Debug, PartialEq, Eq)]
pub enum Opens {
    Nothing,
    /// Um programa, pelo destino.
    Program(String),
    /// Uma pasta publicada pelo painel completo.
    Folder,
    /// O mesmo que outro nome.
    SameAs(String),
    /// Outro computador da rede.
    Elsewhere(String),
}

impl Opens {
    pub fn describe(&self) -> String {
        match self {
            Self::Nothing => "Nada escolhido ainda".into(),
            Self::Program(target) => format!("Abre {}", describe_target(target)),
            Self::Folder => "Abre uma pasta publicada pelo painel completo".into(),
            Self::SameAs(other) => format!("Abre o mesmo que {other}"),
            Self::Elsewhere(address) => format!("Vai para o computador {address}"),
        }
    }
}

/// Um destino dividido para a tela: máquina, porta e caminho.
fn split_target(target: &str) -> Option<(String, u16, String)> {
    let uri: ureq::http::Uri = target.parse().ok()?;
    let port = uri.port_u16().unwrap_or(if uri.scheme_str() == Some("https") { 443 } else { 80 });
    Some((uri.host()?.to_owned(), port, uri.path().trim_end_matches('/').to_owned()))
}

fn is_local_name(host: &str) -> bool {
    host == "127.0.0.1" || host.eq_ignore_ascii_case("localhost")
}

fn describe_target(target: &str) -> String {
    let Some((host, port, path)) = split_target(target) else { return "um programa".into() };
    let path = if path.is_empty() { path } else { format!(", em {path}") };
    if is_local_name(&host) {
        format!("o programa da porta {port} deste computador{path}")
    } else {
        format!("o aparelho {host}, porta {port}{path}")
    }
}

/// A situação de um endereço.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum Health {
    Unused,
    /// Atendido por outro computador.
    Remote,
    Off,
    /// O DNS aponta para outro computador.
    Astray,
    /// O servidor HTTPS deste computador está parado.
    NoHttps,
    /// Outro programa ocupa a porta do HTTPS.
    PortTaken,
    Checking,
    Down,
    Uncertified,
    /// No ar, mas só sem HTTPS.
    Plain,
    Up,
}

impl Health {
    pub fn label(self) -> &'static str {
        match self {
            Self::Unused => "Sem uso",
            Self::Remote => "Outro computador",
            Self::Off => "Desligado",
            Self::Astray => "Não chega aqui",
            Self::Checking => "Conferindo…",
            Self::Down | Self::NoHttps | Self::PortTaken => "Fora do ar",
            Self::Uncertified => "No ar, com aviso",
            Self::Plain => "No ar, sem cadeado",
            Self::Up => "No ar",
        }
    }

    pub fn advice(self) -> Option<&'static str> {
        match self {
            Self::Astray => Some(
                "O endereço aponta para outro computador. Escolha de novo, no registro.bl, o que ele abre.",
            ),
            Self::NoHttps => {
                Some("O acesso com cadeado (HTTPS) está parado neste computador. Reinicie o Agent.")
            }
            Self::PortTaken => Some(
                "Outro programa deste computador ocupa a porta dos sites (443). Feche-o e reinicie o Agent.",
            ),
            Self::Plain => Some(
                "O HTTPS está desligado nas configurações do Agent: o endereço só abre com http:// na frente.",
            ),
            Self::Down => Some("O programa não respondeu. Veja se ele está aberto."),
            Self::Uncertified => Some("Falta o certificado, e o navegador vai avisar."),
            _ => None,
        }
    }
}

// ------------------------------------------------------------ validação

fn valid_label(label: &str) -> bool {
    let b = label.as_bytes();
    (1..=63).contains(&b.len())
        && b.iter().all(|c| c.is_ascii_lowercase() || c.is_ascii_digit() || *c == b'-')
        && b[0] != b'-'
        && b[b.len() - 1] != b'-'
}

/// "www" ou "api.loja", com até três partes.
fn valid_name(name: &str) -> bool {
    name.split('.').count() <= 3 && name.split('.').all(valid_label)
}

/// Um nome completo da rede, como "musica.bl".
fn valid_host(host: &str) -> bool {
    let parts: Vec<&str> = host.split('.').collect();
    (2..=5).contains(&parts.len())
        && matches!(parts.last(), Some(&("bl" | "lo")))
        && parts.iter().all(|p| valid_label(p))
}

/// Normaliza um endereço da rede (200::/7), ou devolve `None`.
fn mesh_address(text: &str) -> Option<String> {
    let ip: Ipv6Addr = text.trim().parse().ok()?;
    (ip.octets()[0] & 0xfe == 0x02).then(|| ip.to_string())
}

/// Algo atende nesse destino? Bloqueia por alguns segundos.
pub fn answers(target: &str, timeout: Duration) -> bool {
    let Some((host, port, _)) = split_target(target) else { return false };
    let Ok(addresses) = (host.trim_matches(['[', ']']), port).to_socket_addrs() else { return false };
    addresses.into_iter().any(|a| TcpStream::connect_timeout(&a, timeout).is_ok())
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::api::models::User;

    const HERE: &str = "205:1::1";
    const OTHER: &str = "201:2::2";

    fn site(host: &str, upstream: &str, enabled: bool) -> SiteEntry {
        let kind = if upstream.is_empty() { "static" } else { "proxy" };
        SiteEntry { host: host.into(), kind: kind.into(), upstream: upstream.into(), enabled }
    }

    fn portfolio(txt: &[&str], sites: Vec<SiteEntry>) -> Portfolio {
        let record = DomainRecord {
            domain: "loja.bl".into(),
            owner: "TWFu".into(),
            aaaa: vec![HERE.into()],
            txt: txt.iter().map(|t| (*t).to_owned()).collect(),
        };
        let foreign = DomainRecord { domain: "alheio.bl".into(), owner: "TWFv".into(), ..record.clone() };
        let user = User { username: "ana".into(), public_key: "4d616e".into() };
        Portfolio::new(Sources {
            account: Account { logged_in: true, user, ..Default::default() },
            records: vec![foreign, record],
            sites,
            certificate: Certificate {
                leaf_ca_signed: true,
                leaf_dns: vec!["loja.bl".into(), "*.loja.bl".into()],
                ..Default::default()
            },
            address: HERE.into(),
            https: Https::Working,
        })
    }

    #[test]
    fn mostra_so_o_que_e_da_pessoa() {
        let p =
            portfolio(&[], vec![site("loja.bl", "http://127.0.0.1:3000", true), site("alheio.bl", "", true)]);
        assert_eq!(p.domains.len(), 1);
        assert_eq!(p.sites.len(), 1);
    }

    #[test]
    fn le_os_subdominios_e_ignora_outras_linhas() {
        let p = portfolio(
            &["v=outro", "bl1 www ALIAS loja.bl", "bl1 futuro X y", "bl1 a AAAA 201:2:0::2"],
            vec![],
        );
        let d = &p.domains[0];
        assert_eq!(d.records.len(), 2);
        assert_eq!(d.records[1].value, OTHER);
        assert_eq!(p.hosts(d), ["loja.bl", "a.loja.bl", "www.loja.bl"]);
    }

    #[test]
    fn diz_o_que_abre_e_como_esta() {
        let p = portfolio(
            &["bl1 www ALIAS loja.bl", "bl1 longe AAAA 201:2::2", "bl1 torto AAAA 201:2::2"],
            vec![
                site("loja.bl", "http://127.0.0.1:3000", true),
                site("torto.loja.bl", "http://192.168.0.9:81/x", true),
                site("pasta.loja.bl", "", true),
            ],
        );
        let d = &p.domains[0];
        let up = |host| p.health(d, host, |_| Some(true));
        assert_eq!(p.opens(d, "loja.bl").describe(), "Abre o programa da porta 3000 deste computador");
        assert_eq!(p.opens(d, "www.loja.bl"), Opens::SameAs("loja.bl".into()));
        assert_eq!(p.opens(d, "longe.loja.bl"), Opens::Elsewhere(OTHER.into()));
        assert_eq!(p.opens(d, "torto.loja.bl").describe(), "Abre o aparelho 192.168.0.9, porta 81, em /x");
        assert_eq!(p.opens(d, "pasta.loja.bl"), Opens::Folder);
        assert_eq!(up("loja.bl"), Health::Up);
        assert_eq!(p.health(d, "loja.bl", |_| None), Health::Checking);
        assert_eq!(p.health(d, "loja.bl", |_| Some(false)), Health::Down);
        assert_eq!(up("longe.loja.bl"), Health::Remote);
        // Sem HTTPS nada abre, mesmo com o programa respondendo.
        let sem_https = Portfolio { https: Https::Stopped, ..p.clone() };
        assert_eq!(sem_https.health(d, "loja.bl", |_| Some(true)), Health::NoHttps);
        assert_eq!(sem_https.health(d, "longe.loja.bl", |_| None), Health::Remote);
        let ocupada = Portfolio { https: Https::Moved, ..p.clone() };
        assert_eq!(ocupada.health(d, "loja.bl", |_| Some(true)), Health::PortTaken);
        let sem_cadeado = Portfolio { https: Https::Disabled, ..p.clone() };
        assert_eq!(sem_cadeado.health(d, "loja.bl", |_| Some(true)), Health::Plain);
        assert_eq!(sem_cadeado.health(d, "loja.bl", |_| Some(false)), Health::Down);
        assert_eq!(up("torto.loja.bl"), Health::Astray);
    }

    #[test]
    fn apelidos_em_circulo_nao_travam() {
        let p = portfolio(
            &["bl1 a ALIAS b.loja.bl", "bl1 b ALIAS a.loja.bl"],
            vec![site("a.loja.bl", "http://127.0.0.1:1", true)],
        );
        assert_eq!(p.health(&p.domains[0], "a.loja.bl", |_| Some(true)), Health::Astray);
    }

    /// À vista (até a versão 0.1.33 do Agent) ou não, ela não vai para a tela.
    #[test]
    fn senha_do_destino_nao_e_mostrada() {
        for target in
            ["http://ana:***@10.0.0.4:8080", "http://ana:b@10.0.0.4:8080", "http://10.0.0.4:8080/?token=b"]
        {
            let text = Opens::Program(target.into()).describe();
            assert_eq!(text, "Abre o aparelho 10.0.0.4, porta 8080", "{target}");
        }
    }

    #[test]
    fn valida_nomes_e_enderecos() {
        assert!(valid_name("www") && valid_name("api.loja") && !valid_name("a.b.c.d"));
        assert!(!valid_name("-a") && !valid_name("ação") && !valid_name("") && !valid_name("Loja"));
        assert!(valid_host("musica.bl") && !valid_host("musica.com") && !valid_host("bl"));
        assert_eq!(mesh_address("0205:1:0::1").as_deref(), Some(HERE));
        assert_eq!(mesh_address("fe80::1"), None);
    }
}
