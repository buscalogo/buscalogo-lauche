//! Os domínios da pessoa: o que cada endereço abre e como mudar isso.
//!
//! São as mesmas regras do site registro.bl. Aqui não há rede nem tela: uma
//! escolha da pessoa vira uma lista de [`Step`], que o serviço executa.

use std::net::{IpAddr, Ipv6Addr, SocketAddr, TcpListener, TcpStream, ToSocketAddrs};
use std::time::Duration;

use crate::api::models::{Account, Certificate, DomainRecord, Https, Settings, SiteEntry};
use crate::api::owns;

/// Marca das linhas TXT que guardam subdomínios (`internal/subdominio`).
const TXT_PREFIX: &str = "bl1 ";
/// Subdomínios por domínio.
const MAX_RECORDS: usize = 50;
/// Portas internas que o Agent usa sempre.
const OWN_PORTS: [u16; 6] = [4369, 4401, 4402, 4403, 5984, 9970];
/// Portas comuns de programas, conferidas ao escolher um.
pub const COMMON_PORTS: [u16; 12] = [3000, 3001, 4000, 4200, 5000, 5173, 8000, 8080, 8081, 8100, 8888, 9000];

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
    /// O registro como veio, para conferir a versão ao salvar.
    pub source: DomainRecord,
    pub addresses: Vec<String>,
    pub records: Vec<Record>,
    /// Linhas TXT que não são subdomínios: voltam como vieram.
    other_txt: Vec<String>,
}

impl Domain {
    pub fn new(source: DomainRecord) -> Self {
        let (mut records, mut other_txt) = (Vec::new(), Vec::new());
        for line in &source.txt {
            match parse_record(line) {
                Some(r) => records.push(r),
                None => other_txt.push(line.clone()),
            }
        }
        Self { addresses: source.aaaa.clone(), records, other_txt, source }
    }

    pub fn name(&self) -> &str {
        &self.source.domain
    }

    /// O registro a enviar, com os endereços e subdomínios atuais.
    fn to_record(&self) -> DomainRecord {
        let line = |r: &Record| {
            let kind = if r.kind == RecordKind::Address { "AAAA" } else { "ALIAS" };
            format!("{TXT_PREFIX}{} {kind} {}", r.name, r.value)
        };
        let mut lines: Vec<String> = self.records.iter().map(line).collect();
        lines.sort();
        lines.dedup();
        DomainRecord {
            aaaa: self.addresses.clone(),
            txt: self.other_txt.iter().cloned().chain(lines).collect(),
            ..self.source.clone()
        }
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
    /// O nome como está na configuração, que pode ter maiúsculas.
    stored_host: String,
    /// `None` para uma pasta publicada.
    pub target: Option<String>,
    pub enabled: bool,
    /// Pastas e sites definidos em arquivo só mudam no painel completo.
    pub editable: bool,
    pub certified: bool,
}

/// Tudo o que a tela "Meus domínios" mostra.
#[derive(Clone, Debug, Default, PartialEq)]
pub struct Portfolio {
    /// Há conta aberta para assinar mudanças?
    pub signed_in: bool,
    /// O programa instalado é o cliente leve, que não publica nada.
    pub light_client: bool,
    /// Endereço deste computador na rede, ou vazio.
    pub address: String,
    pub domains: Vec<Domain>,
    pub sites: Vec<Site>,
    pub own_ports: Vec<u16>,
    pub https: Https,
}

/// As respostas da API que formam um [`Portfolio`].
pub struct Sources {
    pub account: Account,
    pub records: Vec<DomainRecord>,
    pub sites: Vec<SiteEntry>,
    pub settings: Settings,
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
        let configured = |host: &str| {
            s.settings.sites.iter().any(|c| c.kind == "proxy" && c.host.eq_ignore_ascii_case(host))
        };
        let sites = s.sites.into_iter().filter_map(|e| {
            let host = e.host.to_lowercase();
            own(&host).then(|| Site {
                target: (e.kind == "proxy").then_some(e.upstream),
                enabled: e.enabled,
                editable: configured(&host),
                certified: s.certificate.covers(&host),
                stored_host: e.host,
                host,
            })
        });
        let c = &s.settings;
        let mut own_ports = OWN_PORTS.to_vec();
        own_ports.extend([c.web.port, c.web.tls.port, c.couchdb.port, c.registry.listen_port]);
        own_ports.push(c.registry.listen_port.saturating_add(1));
        own_ports.extend(c.api.listen.rsplit(':').next().and_then(|p| p.parse::<u16>().ok()));
        Self {
            signed_in: s.account.logged_in,
            light_client: s.account.account_disabled,
            address: s.address,
            sites: sites.collect(),
            domains,
            own_ports,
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

    /// Endereços que podem servir de modelo para "o mesmo que outro", e os que
    /// só não podem por causa da senha escondida no destino.
    pub fn twins(&self, d: &Domain, host: &str) -> (Vec<String>, Vec<String>) {
        let mut hosts = self.hosts(d);
        hosts.retain(|h| h != host && matches!(self.opens(d, h), Opens::Program(_) | Opens::Elsewhere(_)));
        hosts.into_iter().partition(|h| self.copy_target(d, host, h).is_ok())
    }

    /// O destino que `host` recebe para abrir o mesmo que `twin`.
    fn copy_target(&self, d: &Domain, host: &str, twin: &str) -> Result<Option<String>, String> {
        let target = self.site(twin).and_then(|s| s.target.clone());
        if !target.as_deref().is_some_and(masked) {
            return Ok(target);
        }
        // Se já abre o mesmo, o Agent mantém a senha que guardou para ele.
        let follows = d.values(host).contains(&(RecordKind::Alias, twin));
        if follows && self.site(host).is_some_and(|s| s.target == target) {
            return Ok(target);
        }
        Err(format!(
            "O programa de {twin} usa uma senha, e esta janela não consegue copiá-la. Faça a mudança no painel completo, escrevendo a senha de novo."
        ))
    }

    /// Traduz a escolha em mudanças de site e de DNS, só do que mudou.
    pub fn plan(&self, d: &Domain, host: &str, choice: &Choice) -> Result<Vec<Step>, String> {
        let current = self.site(host);
        let mut target = None;
        // `None` mantém os registros do nome.
        let mut values: Option<Vec<(RecordKind, String)>> = None;
        // Escrever o nome de um endereço do próprio domínio dá no mesmo.
        let same = match choice {
            Choice::Name(name) if self.hosts(d).contains(name) => Some(Choice::SameAs(name.clone())),
            _ => None,
        };
        let choice = same.as_ref().unwrap_or(choice);
        match choice {
            Choice::Program(t) => {
                if self.address.is_empty() {
                    return Err("Este computador ainda não entrou na rede BuscaLogo. Espere um pouco e tente de novo.".into());
                }
                target = Some(t.clone());
                if !d.values(host).iter().any(|(_, v)| self.is_here(v)) {
                    values = Some(vec![(RecordKind::Address, self.address.clone())]);
                }
            }
            Choice::SameAs(twin) => {
                values = Some(vec![(RecordKind::Alias, twin.clone())]);
                // Quem atende precisa conhecer os dois nomes, então o programa
                // é ligado também neste.
                target = self.copy_target(d, host, twin)?;
            }
            Choice::Name(name) => values = Some(vec![(RecordKind::Alias, name.clone())]),
            Choice::Address(a) => values = Some(vec![(RecordKind::Address, a.clone())]),
            Choice::Nothing => {}
            Choice::Remove => values = Some(Vec::new()),
        }

        if current.is_some_and(|s| !s.editable) {
            return Err(format!("{host} é administrado pelo painel completo. Faça a mudança por lá."));
        }
        let mut steps = Vec::new();
        let mut put = |host: &str, target: &Option<String>, enabled: bool| {
            let site = self.site(host);
            let stored = site.map_or(host, |s| s.stored_host.as_str()).to_owned();
            match target {
                Some(t) => steps.push(Step::SaveSite { host: stored, target: t.clone(), enabled }),
                None if site.is_some() => steps.push(Step::RemoveSite { host: stored }),
                None => {}
            }
        };
        put(host, &target, true);
        // Endereços que abrem "o mesmo que este" acompanham a mudança.
        let program = if let Choice::Program(t) = choice { Some(t.clone()) } else { None };
        for r in d.records.iter().filter(|r| r.kind == RecordKind::Alias && r.value == host) {
            let follower = format!("{}.{}", r.name, d.name());
            let site = self.site(&follower);
            if site.is_none_or(|s| s.editable) {
                put(&follower, &program, site.is_none_or(|s| s.enabled));
            }
        }

        if let Some(values) = values {
            let mut next = d.clone();
            if host == d.name() {
                next.addresses = values.into_iter().map(|(_, v)| v).collect();
            } else {
                let short = d.short(host);
                next.records.retain(|r| r.name != short);
                let new = values.into_iter().map(|(kind, value)| Record { name: short.into(), kind, value });
                next.records.extend(new);
                if next.records.len() > MAX_RECORDS {
                    return Err(format!("O limite é de {MAX_RECORDS} endereços por domínio."));
                }
            }
            steps.push(Step::SaveDns(next.to_record()));
        }
        Ok(steps)
    }

    /// Liga ou desliga o programa de um endereço, sem mudar o resto.
    pub fn switch(&self, host: &str, enabled: bool) -> Vec<Step> {
        let site = self.site(host).filter(|s| s.editable);
        let step = site.and_then(|s| {
            Some(Step::SaveSite { host: s.stored_host.clone(), target: s.target.clone()?, enabled })
        });
        step.into_iter().collect()
    }

    /// Lê o destino digitado: `3000`, `192.168.0.10:3000` ou uma URL. Aceita
    /// só programas deste computador ou da rede local, e nunca os serviços
    /// internos do BuscaLogo, que não têm senha.
    pub fn parse_target(&self, raw: &str) -> Result<String, String> {
        const HELP: &str = "Escreva o endereço e a porta, como 192.168.0.10:3000.";
        let raw = raw.trim();
        let raw = if raw.parse::<u32>().is_ok() { format!("127.0.0.1:{raw}") } else { raw.to_owned() };
        let raw = if raw.contains("://") { raw } else { format!("http://{raw}") };
        if raw.contains('@') {
            return Err(
                "Esta janela não guarda usuário e senha no endereço. Para isso, use o painel completo."
                    .into(),
            );
        }
        if raw.contains(['?', '#', ' ']) {
            return Err(HELP.into());
        }
        let uri: ureq::http::Uri = raw.parse().map_err(|_| HELP)?;
        let scheme = uri.scheme_str().filter(|s| matches!(*s, "http" | "https")).ok_or(HELP)?;
        let host = uri.host().ok_or(HELP)?.trim_matches(['[', ']']);
        let host = if host.eq_ignore_ascii_case("localhost") { "127.0.0.1" } else { host };
        let ip = host.parse::<IpAddr>().ok().filter(|ip| ip.is_loopback() || is_private(ip));
        let ip = ip.ok_or("O destino precisa ser um programa deste computador ou da sua rede local.")?;
        // A porta escrita, mesmo inválida, vem depois do último ":".
        let authority = uri.authority().map_or("", |a| a.as_str());
        let written = authority.rsplit(']').next().and_then(|a| a.rsplit_once(':')).map(|(_, p)| p);
        let port = match written {
            Some(p) => p.parse::<u16>().ok().filter(|p| *p > 0).ok_or("A porta vai de 1 a 65535.")?,
            None if scheme == "https" => 443,
            None => 80,
        };
        if self.own_ports.contains(&port) && is_own(ip) {
            return Err(format!("A porta {port} é usada pelo próprio BuscaLogo e não pode ser publicada."));
        }
        let path = uri.path().trim_end_matches('/');
        Ok(format!("{scheme}://{}{path}", SocketAddr::new(ip, port)))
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
pub fn split_target(target: &str) -> Option<(String, u16, String)> {
    let uri: ureq::http::Uri = target.parse().ok()?;
    let port = uri.port_u16().unwrap_or(if uri.scheme_str() == Some("https") { 443 } else { 80 });
    Some((uri.host()?.to_owned(), port, uri.path().trim_end_matches('/').to_owned()))
}

/// O Agent escondeu uma senha deste destino? É assim que ele a devolve desde a
/// versão 0.1.34, em `http://ana:***@…` ou `?token=***`.
fn masked(target: &str) -> bool {
    const MASK: &str = "***";
    let (base, query) = target.split_once('?').unwrap_or((target, ""));
    let in_query = query.split(['&', '#']).any(|p| p.split_once('=').is_some_and(|(_, v)| v == MASK));
    in_query || login(base).is_some_and(|l| l.ends_with(&format!(":{MASK}")))
}

/// O `usuário:senha` de um destino.
fn login(target: &str) -> Option<&str> {
    let authority = target.split_once("://")?.1.split(['/', '?', '#']).next()?;
    authority.rsplit_once('@').map(|(login, _)| login)
}

/// O destino traz usuário, senha ou outro dado que esta janela não edita, à
/// vista ou não? Então ele não vai para a tela.
pub fn has_secret(target: &str) -> bool {
    login(target).is_some() || target.contains('?')
}

/// O destino é um programa simples deste computador, só com a porta?
pub fn local_port(target: &str) -> Option<u16> {
    if has_secret(target) {
        return None;
    }
    let (host, port, path) = split_target(target)?;
    let local = target.starts_with("http://") && path.is_empty() && is_local_name(&host);
    local.then_some(port)
}

pub fn is_local_name(host: &str) -> bool {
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
            Self::Astray => Some("O endereço aponta para outro computador. Use Mudar e salve de novo."),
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

/// O que a pessoa escolheu para um endereço.
#[derive(Clone, Debug, PartialEq, Eq)]
pub enum Choice {
    /// Um programa, pelo destino já conferido por [`Portfolio::parse_target`].
    Program(String),
    /// O mesmo que outro endereço do domínio.
    SameAs(String),
    /// Outro computador, pelo nome.
    Name(String),
    /// Outro computador, pelo endereço na rede.
    Address(String),
    Nothing,
    /// Excluir o subdomínio.
    Remove,
}

/// Uma mudança a pedir ao Agent.
#[derive(Clone, Debug, PartialEq)]
pub enum Step {
    SaveSite { host: String, target: String, enabled: bool },
    RemoveSite { host: String },
    SaveDns(DomainRecord),
}

// ------------------------------------------------------------ validação

fn valid_label(label: &str) -> bool {
    let b = label.as_bytes();
    (1..=63).contains(&b.len())
        && b.iter().all(|c| c.is_ascii_lowercase() || c.is_ascii_digit() || *c == b'-')
        && b[0] != b'-'
        && b[b.len() - 1] != b'-'
}

/// Um nome registrável, sem a terminação.
pub fn valid_domain_label(label: &str) -> bool {
    valid_label(label)
}

/// "www" ou "api.loja", com até três partes.
pub fn valid_name(name: &str) -> bool {
    name.split('.').count() <= 3 && name.split('.').all(valid_label)
}

/// Um nome completo da rede, como "musica.bl".
pub fn valid_host(host: &str) -> bool {
    let parts: Vec<&str> = host.split('.').collect();
    (2..=5).contains(&parts.len())
        && matches!(parts.last(), Some(&("bl" | "lo")))
        && parts.iter().all(|p| valid_label(p))
}

/// Normaliza um endereço da rede (200::/7), ou devolve `None`.
pub fn mesh_address(text: &str) -> Option<String> {
    let ip: Ipv6Addr = text.trim().parse().ok()?;
    (ip.octets()[0] & 0xfe == 0x02).then(|| ip.to_string())
}

fn is_private(ip: &IpAddr) -> bool {
    match ip {
        IpAddr::V4(ip) => ip.is_private(),
        IpAddr::V6(ip) => ip.is_unique_local(),
    }
}

/// O IP é deste computador? Só dá para abrir uma porta nos próprios IPs.
fn is_own(ip: IpAddr) -> bool {
    ip.is_loopback() || TcpListener::bind((ip, 0)).is_ok()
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
            ttl: 300,
            nonce: 4,
            ..Default::default()
        };
        let foreign = DomainRecord { domain: "alheio.bl".into(), owner: "TWFv".into(), ..record.clone() };
        let user = User { username: "ana".into(), public_key: "4d616e".into() };
        Portfolio::new(Sources {
            account: Account { logged_in: true, user, ..Default::default() },
            records: vec![foreign, record],
            settings: Settings { sites: sites.clone(), ..Default::default() },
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

    fn dns(steps: &[Step]) -> &DomainRecord {
        match steps.last() {
            Some(Step::SaveDns(r)) => r,
            other => panic!("sem DNS: {other:?}"),
        }
    }

    #[test]
    fn mostra_so_o_que_e_da_pessoa() {
        let p =
            portfolio(&[], vec![site("loja.bl", "http://127.0.0.1:3000", true), site("alheio.bl", "", true)]);
        assert_eq!(p.domains.len(), 1);
        assert_eq!(p.sites.len(), 1);
    }

    #[test]
    fn le_e_grava_subdominios_sem_perder_outras_linhas() {
        let p = portfolio(
            &["v=outro", "bl1 www ALIAS loja.bl", "bl1 futuro X y", "bl1 a AAAA 201:2:0::2"],
            vec![],
        );
        let d = &p.domains[0];
        assert_eq!(d.records.len(), 2);
        assert_eq!(d.records[1].value, OTHER);
        assert_eq!(p.hosts(d), ["loja.bl", "a.loja.bl", "www.loja.bl"]);
        let steps = p.plan(d, "novo.loja.bl", &Choice::Name("musica.bl".into())).unwrap();
        assert_eq!(steps.len(), 1);
        assert_eq!(
            dns(&steps).txt,
            [
                "v=outro",
                "bl1 futuro X y",
                "bl1 a AAAA 201:2::2",
                "bl1 novo ALIAS musica.bl",
                "bl1 www ALIAS loja.bl"
            ]
        );
        assert_eq!((dns(&steps).nonce, dns(&steps).ttl), (4, 300));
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

    #[test]
    fn escolher_um_programa_so_mexe_no_dns_se_precisar() {
        let p = portfolio(&["bl1 www ALIAS loja.bl"], vec![site("WWW.loja.bl", "http://127.0.0.1:1", false)]);
        let d = &p.domains[0];
        let target = "http://127.0.0.1:3000".to_owned();
        let steps = p.plan(d, "loja.bl", &Choice::Program(target.clone())).unwrap();
        // O endereço que copia este acompanha, e continua desligado.
        assert_eq!(
            steps,
            [
                Step::SaveSite { host: "loja.bl".into(), target: target.clone(), enabled: true },
                Step::SaveSite { host: "WWW.loja.bl".into(), target: target.clone(), enabled: false },
            ]
        );
        let steps = p.plan(d, "api.loja.bl", &Choice::Program(target)).unwrap();
        assert_eq!(steps.len(), 2);
        assert!(dns(&steps).txt.contains(&"bl1 api AAAA 205:1::1".to_owned()));
    }

    #[test]
    fn copiar_apontar_para_outro_desligar_e_excluir() {
        let program = "http://127.0.0.1:3000";
        let p = portfolio(
            &["bl1 www ALIAS loja.bl"],
            vec![site("loja.bl", program, true), site("www.loja.bl", program, true)],
        );
        let d = &p.domains[0];
        assert_eq!(p.twins(d, "www.loja.bl").0, ["loja.bl"]);
        let steps = p.plan(d, "app.loja.bl", &Choice::SameAs("loja.bl".into())).unwrap();
        assert!(
            matches!(&steps[0], Step::SaveSite { host, target, .. } if host == "app.loja.bl" && target == program)
        );

        let steps = p.plan(d, "loja.bl", &Choice::Address(OTHER.into())).unwrap();
        let removed = |h: &str| Step::RemoveSite { host: h.into() };
        assert_eq!(steps[..2], [removed("loja.bl"), removed("www.loja.bl")]);
        assert_eq!(dns(&steps).aaaa, [OTHER]);

        let steps = p.plan(d, "loja.bl", &Choice::Nothing).unwrap();
        assert_eq!(steps, [removed("loja.bl"), removed("www.loja.bl")]);
        let steps = p.plan(d, "www.loja.bl", &Choice::Remove).unwrap();
        assert_eq!(steps[0], removed("www.loja.bl"));
        assert!(dns(&steps).txt.is_empty());
        let off = p.switch("loja.bl", false);
        assert_eq!(off, [Step::SaveSite { host: "loja.bl".into(), target: program.into(), enabled: false }]);
    }

    #[test]
    fn senha_escondida_nunca_vai_para_outro_endereco() {
        const HIDDEN: &str = "http://ana:***@192.168.0.40:8080";
        let p = portfolio(
            &["bl1 www ALIAS loja.bl", "bl1 velho ALIAS loja.bl", "bl1 app AAAA 205:1::1"],
            vec![
                site("loja.bl", HIDDEN, true),
                site("WWW.loja.bl", HIDDEN, false),
                site("velho.loja.bl", "http://ana:***@192.168.0.41:8080", true),
                site("app.loja.bl", "http://127.0.0.1:3000", true),
            ],
        );
        let d = &p.domains[0];
        assert_eq!(p.opens(d, "loja.bl").describe(), "Abre o aparelho 192.168.0.40, porta 8080");

        // Copiar levaria a máscara no lugar da senha.
        let lists = |usable: &str, hidden: &str| (vec![usable.to_owned()], vec![hidden.to_owned()]);
        assert_eq!(p.twins(d, "novo.loja.bl"), lists("app.loja.bl", "loja.bl"));
        for host in ["novo.loja.bl", "app.loja.bl", "velho.loja.bl"] {
            for choice in [Choice::SameAs("loja.bl".into()), Choice::Name("loja.bl".into())] {
                assert!(p.plan(d, host, &choice).unwrap_err().contains("senha"), "{host}");
            }
        }
        // Quem já abre o mesmo pode salvar de novo: o Agent mantém a senha.
        assert_eq!(p.twins(d, "www.loja.bl").0, ["loja.bl", "app.loja.bl"]);
        let kept = |enabled| Step::SaveSite { host: "WWW.loja.bl".into(), target: HIDDEN.into(), enabled };
        assert_eq!(p.plan(d, "www.loja.bl", &Choice::SameAs("loja.bl".into())).unwrap()[0], kept(true));
        // Ligar e desligar também devolve o mesmo destino, no mesmo endereço.
        assert_eq!(p.switch("www.loja.bl", true), [kept(true)]);

        // Trocar o destino manda só o que foi escrito.
        let new = p.parse_target("192.168.0.40:9000").unwrap();
        let steps = p.plan(d, "loja.bl", &Choice::Program(new)).unwrap();
        assert!(!format!("{steps:?}").contains("***"), "{steps:?}");
    }

    #[test]
    fn reconhece_senha_no_destino() {
        for t in ["http://a:***@h:1", "http://h/x?token=***", "http://h/?a=1&senha=***#x"] {
            assert!(masked(t) && has_secret(t), "{t}");
        }
        // Até a versão 0.1.33 a senha vem à vista: pode ser copiada, não mostrada.
        for t in ["http://a:b@h:1", "http://a:b@127.0.0.1:1", "http://h/?token=b"] {
            assert!(!masked(t) && has_secret(t) && local_port(t).is_none(), "{t}");
        }
        for t in ["http://h:1", "http://h/***", "http://h/a@b"] {
            assert!(!masked(t) && !has_secret(t), "{t}");
        }
        let p = Portfolio::default();
        assert!(p.parse_target("http://ana:***@10.0.0.1:80").unwrap_err().contains("painel completo"));
    }

    #[test]
    fn nunca_troca_uma_pasta_publicada() {
        let p = portfolio(&[], vec![site("loja.bl", "", true)]);
        assert!(p.plan(&p.domains[0], "loja.bl", &Choice::Program("http://127.0.0.1:3000".into())).is_err());
        assert!(p.switch("loja.bl", false).is_empty());
    }

    #[test]
    fn so_publica_programas_daqui_ou_da_rede_local() {
        let p = Portfolio { own_ports: vec![9970, 5984], ..Default::default() };
        let ok = |raw: &str| p.parse_target(raw).unwrap();
        assert_eq!(ok("3000"), "http://127.0.0.1:3000");
        assert_eq!(ok(" localhost:8080/ "), "http://127.0.0.1:8080");
        assert_eq!(ok("192.168.0.10"), "http://192.168.0.10:80");
        assert_eq!(ok("https://10.0.0.1/app/"), "https://10.0.0.1:443/app");
        assert_eq!(ok("[fd00::1]:81"), "http://[fd00::1]:81");
        for bad in [
            "",
            "9970",
            "localhost:5984",
            "0",
            "70000",
            "1.1.1.1:80",
            "exemplo.com:80",
            "[205:1::1]:80",
            "ftp://10.0.0.1",
            "u@10.0.0.1:80",
            "10.0.0.1:80?x",
            "10.0.0.1:80#x",
            "10.0.0.1:99999",
            "127.0.0.1:",
        ] {
            assert!(p.parse_target(bad).is_err(), "{bad}");
        }
    }

    #[test]
    fn valida_nomes_e_enderecos() {
        assert!(valid_name("www") && valid_name("api.loja") && !valid_name("a.b.c.d"));
        assert!(!valid_name("-a") && !valid_name("ação") && !valid_name("") && !valid_name("Loja"));
        assert!(valid_host("musica.bl") && !valid_host("musica.com") && !valid_host("bl"));
        assert_eq!(mesh_address("0205:1:0::1").as_deref(), Some(HERE));
        assert_eq!(mesh_address("fe80::1"), None);
        assert_eq!(local_port("http://localhost:3000"), Some(3000));
        assert_eq!(local_port("http://127.0.0.1:3000/x"), None);
    }
}
