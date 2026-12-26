//! Respostas da API local, só com os campos que o app usa.
//!
//! O `/api/status` traz a configuração inteira, inclusive senhas de serviços
//! internos. O que não está aqui é descartado na leitura.

use std::collections::HashSet;

use serde::{Deserialize, Deserializer};

/// Listas vazias chegam do Go como `null`.
fn nullable<'de, D: Deserializer<'de>, T: Default + Deserialize<'de>>(d: D) -> Result<T, D::Error> {
    Ok(Option::<T>::deserialize(d)?.unwrap_or_default())
}

#[derive(Clone, Debug, Default, Deserialize, PartialEq)]
#[serde(default)]
pub struct Status {
    pub version: String,
    /// "system" quando o computador usa o DNS do BuscaLogo.
    pub dns_mode: String,
    /// "dns" no cliente leve; vazio no Agent completo.
    pub profile: String,
    pub services: Services,
    pub system: System,
    /// O servidor dos sites publicados.
    pub web: Option<WebServer>,
    pub autostart: bool,
    pub config: Settings,
}

#[derive(Clone, Debug, Default, Deserialize, PartialEq)]
#[serde(default)]
pub struct Services {
    pub coredns: ServiceState,
    pub yggdrasil: ServiceState,
}

#[derive(Clone, Debug, Default, Deserialize, PartialEq)]
#[serde(default)]
pub struct ServiceState {
    pub state: String,
}

impl ServiceState {
    pub fn running(&self) -> bool {
        self.state == "running"
    }
}

#[derive(Clone, Debug, Default, Deserialize, PartialEq)]
#[serde(default)]
pub struct WebServer {
    pub tls_running: bool,
    /// Em que porta o HTTPS ficou: com a dele ocupada, o Agent usa a 8443.
    pub tls_port: u16,
}

/// O acesso aos sites deste computador com cadeado.
#[derive(Clone, Copy, Debug, Default, PartialEq, Eq)]
pub enum Https {
    /// Funcionando, ou a versão do Agent não informa.
    #[default]
    Working,
    Stopped,
    /// Funciona em outra porta, porque a dos sites está ocupada.
    Moved,
    /// Desligado nas configurações.
    Disabled,
}

/// O site registro.bl funciona neste computador?
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum RegistrySite {
    Ready,
    /// O navegador não encontra os endereços .bl.
    NoDns,
    /// O Agent só atende o site se a API dele não estiver aberta para a rede.
    Refused,
}

impl Status {
    pub fn registry_site(&self) -> RegistrySite {
        let listen = self.config.api.listen.trim();
        let host = listen.rsplit_once(':').map_or(listen, |(host, _)| host);
        // A mesma regra do Agent (`apiExposed`).
        if !listen.is_empty() && !matches!(host, "127.0.0.1" | "localhost" | "[::1]") {
            RegistrySite::Refused
        } else if !self.system.uses_buscalogo_dns || !self.services.coredns.running() {
            RegistrySite::NoDns
        } else {
            RegistrySite::Ready
        }
    }

    /// É o BuscaLogo DNS: abre os sites da rede, sem conta e sem publicar.
    pub fn light(&self) -> bool {
        self.profile == "dns"
    }

    /// No Windows o Agent é um serviço: não pede senha, e não vê os navegadores.
    pub fn on_windows(&self) -> bool {
        self.system.platform == "windows"
    }

    pub fn https(&self) -> Https {
        let (Some(web), wanted) = (&self.web, &self.config.web.tls) else { return Https::Working };
        match web.tls_running {
            true if [0, web.tls_port].contains(&wanted.port) || web.tls_port == 0 => Https::Working,
            true => Https::Moved,
            false if wanted.enabled == Some(false) || wanted.mode == "off" => Https::Disabled,
            false => Https::Stopped,
        }
    }
}

#[derive(Clone, Debug, Default, Deserialize, PartialEq)]
#[serde(default)]
pub struct System {
    /// "linux" ou "windows".
    pub platform: String,
    pub uses_buscalogo_dns: bool,
}

#[derive(Clone, Debug, Default, Deserialize, PartialEq)]
#[serde(default)]
pub struct Settings {
    pub api: ApiSettings,
    pub web: WebSettings,
    pub couchdb: PortSetting,
    pub registry: RegistrySettings,
    #[serde(deserialize_with = "nullable")]
    pub sites: Vec<SiteEntry>,
}

#[derive(Clone, Debug, Default, Deserialize, PartialEq)]
#[serde(default)]
pub struct ApiSettings {
    pub listen: String,
}

#[derive(Clone, Debug, Default, Deserialize, PartialEq)]
#[serde(default)]
pub struct WebSettings {
    pub port: u16,
    pub tls: TlsSettings,
}

#[derive(Clone, Debug, Default, Deserialize, PartialEq)]
#[serde(default)]
pub struct TlsSettings {
    pub port: u16,
    pub enabled: Option<bool>,
    pub mode: String,
}

#[derive(Clone, Debug, Default, Deserialize, PartialEq)]
#[serde(default)]
pub struct PortSetting {
    pub port: u16,
}

#[derive(Clone, Debug, Default, Deserialize, PartialEq)]
#[serde(default)]
pub struct RegistrySettings {
    pub listen_port: u16,
}

/// Um site publicado por este computador.
#[derive(Clone, Debug, Default, Deserialize, PartialEq)]
#[serde(default)]
pub struct SiteEntry {
    pub host: String,
    /// "proxy" ou "static".
    #[serde(rename = "type")]
    pub kind: String,
    pub upstream: String,
    pub enabled: bool,
}

#[derive(Deserialize)]
pub(super) struct SiteList {
    #[serde(default, deserialize_with = "nullable")]
    pub sites: Vec<SiteEntry>,
}

#[derive(Deserialize)]
pub(super) struct MeshReply {
    pub info: Mesh,
}

/// A conexão com a rede.
#[derive(Clone, Debug, Default, Deserialize, PartialEq)]
#[serde(default)]
pub struct Mesh {
    pub reachable: bool,
    #[serde(rename = "self", deserialize_with = "nullable")]
    pub own: MeshSelf,
    #[serde(deserialize_with = "nullable")]
    pub peers: Vec<MeshPeer>,
}

impl Mesh {
    /// Vizinhos com conexão de pé. O mesmo computador costuma aparecer mais de
    /// uma vez, por caminhos diferentes.
    pub fn connected(&self) -> usize {
        let up = self.peers.iter().filter(|p| p.uptime > 0.0);
        let (known, unknown): (Vec<_>, Vec<_>) = up.partition(|p| !p.address.is_empty());
        let distinct: HashSet<_> = known.iter().map(|p| &p.address).collect();
        distinct.len() + unknown.len()
    }
}

#[derive(Clone, Debug, Default, Deserialize, PartialEq)]
#[serde(default)]
pub struct MeshSelf {
    pub address: String,
}

#[derive(Clone, Debug, Default, Deserialize, PartialEq)]
#[serde(default)]
pub struct MeshPeer {
    pub address: String,
    /// Segundos de conexão, ou zero sem ela.
    pub uptime: f64,
}

#[derive(Clone, Debug, Default, Deserialize, PartialEq)]
#[serde(default)]
pub struct Account {
    pub has_account: bool,
    pub logged_in: bool,
    /// O cliente leve não tem conta.
    pub account_disabled: bool,
    #[serde(rename = "chave", deserialize_with = "key_state")]
    pub key: KeyState,
    #[serde(deserialize_with = "nullable")]
    pub user: User,
    /// "file" ou "couchdb"; vazio quando o Agent não conta.
    pub storage: String,
}

/// O que o Agent disse da conta, antes de decidir se dá para acreditar.
#[derive(Deserialize)]
pub(super) struct AccountAnswer {
    #[serde(flatten)]
    account: Account,
    /// Falta quando o Agent, a partir da 0.1.35, não sabe se há conta.
    #[serde(default, rename = "has_account")]
    known: Option<bool>,
    #[serde(default, rename = "conta_indisponivel")]
    unavailable: bool,
    #[serde(default)]
    error: String,
    #[serde(default)]
    login_required: bool,
    /// Falso, sem conta nem `chave`: há uma chave, mas esta janela não foi
    /// reconhecida e o Agent não detalha.
    #[serde(default)]
    setup_required: Option<bool>,
}

impl AccountAnswer {
    /// `None`: o Agent não conseguiu consultar a conta.
    pub fn account(self) -> Option<Account> {
        let known = self.known?;
        if self.unavailable || !self.error.is_empty() {
            return None;
        }
        let mut account = self.account;
        // Quem pede para entrar tem uma conta.
        account.has_account = known || self.login_required || account.logged_in;
        if !account.found() && self.setup_required == Some(false) {
            account.key = KeyState::Unregistered;
        }
        Some(account)
    }
}

impl Account {
    /// O Agent garante que há uma conta, ou só não a encontrou?
    pub(super) fn found(&self) -> bool {
        self.has_account || self.logged_in || self.account_disabled || self.key == KeyState::Unregistered
    }

    /// Com o banco de dados fora do ar, o Agent até a 0.1.34 responde que não
    /// há conta.
    pub(super) fn in_database(&self) -> bool {
        self.storage != "file"
    }
}

#[derive(Default, Deserialize)]
#[serde(default)]
pub(super) struct DatabaseReply {
    pub info: Database,
}

#[derive(Default, Deserialize)]
#[serde(default)]
pub(super) struct Database {
    reachable: bool,
    /// Vazio também quando o banco recusa a senha do Agent.
    #[serde(deserialize_with = "nullable")]
    databases: Vec<String>,
}

impl Database {
    pub fn readable(&self) -> bool {
        self.reachable && !self.databases.is_empty()
    }
}

impl Account {
    /// Recuperar outra conta aqui tiraria do lugar uma chave que serve para
    /// alguma coisa? Sem chave, ou com ela danificada, não há o que perder.
    pub fn replaceable(&self) -> bool {
        match self.key {
            KeyState::Missing | KeyState::Damaged => false,
            KeyState::Unregistered => true,
            _ => self.has_account,
        }
    }
}

/// A chave da conta neste computador.
#[derive(Clone, Copy, Debug, Default, PartialEq, Eq)]
pub enum KeyState {
    /// O Agent não disse: até a versão 0.1.33 ele não informa.
    #[default]
    Unknown,
    Good,
    Missing,
    Damaged,
    /// A chave que está aqui é de outra conta.
    Foreign,
    /// Há uma chave, boa ou danificada, e nenhuma conta cadastrada.
    Unregistered,
}

impl KeyState {
    /// Há uma conta, mas com certeza não dá para entrar nela.
    pub fn lost(self) -> bool {
        matches!(self, Self::Missing | Self::Damaged | Self::Foreign)
    }

    /// O caminho é a cópia de segurança ou outra conta no lugar.
    pub fn unusable(self) -> bool {
        self.lost() || self == Self::Unregistered
    }
}

/// Um valor desconhecido não pode esconder a conta inteira.
fn key_state<'de, D: Deserializer<'de>>(d: D) -> Result<KeyState, D::Error> {
    Ok(match serde_json::Value::deserialize(d)?.as_str() {
        Some("ok") => KeyState::Good,
        Some("ausente") => KeyState::Missing,
        Some("danificada") => KeyState::Damaged,
        Some("outra") => KeyState::Foreign,
        Some("sem_cadastro") => KeyState::Unregistered,
        _ => KeyState::Unknown,
    })
}

/// Resposta de criar, entrar e recuperar.
#[derive(Deserialize)]
pub(super) struct AccountReply {
    pub me: Account,
}

#[derive(Clone, Debug, Default, Deserialize, PartialEq)]
#[serde(default)]
pub struct User {
    pub username: String,
    /// Chave pública em hexadecimal.
    #[serde(rename = "publicKey")]
    pub public_key: String,
}

#[derive(Clone, Debug, Default, Deserialize, PartialEq)]
#[serde(default)]
pub struct Update {
    pub latest: String,
    pub available: bool,
    /// idle, checking, downloading, ready, installing, done ou error.
    pub state: String,
    /// Milissegundos desde 1970.
    pub last_check: i64,
    /// Quanto já foi baixado, em porcentagem.
    pub progress: u8,
    /// Esta instalação consegue se atualizar sozinha?
    pub can_install: bool,
    pub release_url: String,
}

impl Update {
    /// Já há uma verificação ou instalação em andamento.
    pub fn working(&self) -> bool {
        matches!(self.state.as_str(), "checking" | "downloading" | "installing")
    }
}

/// O BuscaLogo DNS se atualiza por conta própria, sem a janela.
#[derive(Clone, Debug, Default, Deserialize, PartialEq)]
#[serde(default)]
pub struct SelfUpdate {
    pub supported: bool,
    pub enabled: bool,
    /// idle, checking, downloading ou installing.
    pub state: String,
    pub error: String,
}

/// O registro de um domínio, como a rede o conhece.
#[derive(Clone, Debug, Default, Deserialize, PartialEq)]
#[serde(default)]
pub struct DomainRecord {
    pub domain: String,
    /// Chave pública do dono, em base64.
    pub owner: String,
    #[serde(deserialize_with = "nullable")]
    pub aaaa: Vec<String>,
    #[serde(deserialize_with = "nullable")]
    pub a: Vec<String>,
    #[serde(deserialize_with = "nullable")]
    pub txt: Vec<String>,
    pub ttl: i64,
    /// Sobe a cada mudança.
    pub nonce: u64,
}

#[derive(Deserialize)]
pub(super) struct RegistryList {
    #[serde(default, deserialize_with = "nullable")]
    pub domains: Vec<DomainRecord>,
}

#[derive(Clone, Debug, Default, Deserialize, PartialEq)]
#[serde(default)]
pub struct Certificate {
    /// Assinado pela raiz do BuscaLogo.
    pub leaf_ca_signed: bool,
    #[serde(deserialize_with = "nullable")]
    pub leaf_dns: Vec<String>,
    /// Quando vence, como `2027-03-25T10:00:00Z`.
    pub leaf_not_after: String,
    /// O servidor com HTTPS está de pé?
    pub tls_running: Option<bool>,
    pub system_trust_installed: Option<bool>,
    /// Onde o Agent encontrou o certificado.
    pub browser_profiles: Browsers,
}

/// Os navegadores em que o certificado foi encontrado. O Agent manda as pastas,
/// que têm o nome da pessoa no computador: só o tipo do navegador é guardado.
#[derive(Clone, Copy, Debug, Default, PartialEq, Eq)]
pub struct Browsers {
    chrome: bool,
    firefox: bool,
}

impl Browsers {
    pub fn names(self) -> Vec<&'static str> {
        let all = [(self.chrome, "Chrome e parecidos"), (self.firefox, "Firefox")];
        all.into_iter().filter(|(found, _)| *found).map(|(_, name)| name).collect()
    }
}

impl<'de> Deserialize<'de> for Browsers {
    fn deserialize<D: Deserializer<'de>>(d: D) -> Result<Self, D::Error> {
        let folders: Vec<String> = nullable(d)?;
        // Editores de código também aparecem na lista, e não contam.
        Ok(Self {
            chrome: folders.iter().any(|f| f.trim_end_matches('/').ends_with(".pki/nssdb")),
            firefox: folders.iter().any(|f| f.contains("firefox")),
        })
    }
}

/// Resposta de ativar ou desativar o DNS.
#[derive(Deserialize)]
pub(super) struct DnsReply {
    #[serde(default)]
    pub system: System,
}

/// Resposta de instalar o certificado.
#[derive(Deserialize)]
#[serde(default)]
#[derive(Default)]
pub(super) struct TrustReply {
    pub system_trust_installed: bool,
    pub system_warning: String,
    pub browsers_warning: String,
}

#[derive(Deserialize)]
pub(super) struct AutostartReply {
    #[serde(default)]
    pub enabled: bool,
}

impl Certificate {
    pub fn covers(&self, host: &str) -> bool {
        let host = host.to_lowercase();
        let covers = |name: &String| {
            let name = name.to_lowercase();
            match name.strip_prefix("*.") {
                Some(rest) => {
                    host.split_once('.').is_some_and(|(label, tail)| !label.is_empty() && tail == rest)
                }
                None => name == host,
            }
        };
        self.leaf_ca_signed && self.leaf_dns.iter().any(covers)
    }
}
