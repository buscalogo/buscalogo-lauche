//! Cliente da API local do Agent.
//!
//! Bloqueante de propósito: só é chamado por threads de trabalho, nunca pela
//! thread da interface. Usa as mesmas rotas do painel HTML, que o Agent abre
//! para programas deste computador.

pub mod models;

use std::fmt;
use std::time::Duration;

use serde::de::DeserializeOwned;
use serde_json::{Value, json};
use ureq::Agent;
use ureq::http::{Response, Uri};
use zeroize::Zeroizing;

use models::{
    Account, AccountAnswer, AccountReply, AutostartReply, Availability, Certificate, DatabaseReply, DnsReply,
    DomainRecord, KeyState, LookupReply, Mesh, MeshReply, RegisterReply, RegistryList, SelfUpdate, SiteEntry,
    SiteList, Status, TrustReply, Update,
};

/// Consultas respondidas pelo próprio computador.
const QUICK: Duration = Duration::from_secs(10);
/// Pedidos que passam pelo registro de domínios, na rede.
const SLOW: Duration = Duration::from_secs(60);
/// Pedidos que esperam a senha de administrador, às vezes mais de uma vez.
const PASSWORD: Duration = Duration::from_secs(300);
/// O Agent espera o banco de dados por um minuto e meio, depois de parar o antigo.
const REPAIR: Duration = Duration::from_secs(180);
/// O Agent desiste de baixar em quinze minutos.
const DOWNLOAD: Duration = Duration::from_secs(16 * 60);
/// Maior resposta aceita: a lista de domínios cresce com a rede.
const MAX_BODY: u64 = 32 * 1024 * 1024;
/// Cookie da sessão da conta.
const SESSION_COOKIE: &str = "bl_account_session";

const REPAIRING: &str = "O banco de dados já está sendo reparado. Espere um pouco.";
const HAS_ACCOUNT: &str =
    "Este computador já tem uma conta. Entre nela ou recupere-a com a cópia de segurança.";
const WORKING: &str = "A conta deste computador está funcionando; nada foi trocado. Entre nela.";
const GENERIC: &str = "O Agent não conseguiu concluir o pedido. Tente de novo.";

#[derive(Debug, Clone, PartialEq)]
pub enum ApiError {
    /// Ninguém atende no endereço do Agent.
    Offline,
    /// O Agent aceitou a conexão, mas não respondeu a tempo.
    Timeout,
    /// O Agent recusou, com uma explicação já em linguagem comum.
    Refused(String),
    /// A resposta não é a de um Agent.
    Unexpected,
    /// É preciso entrar na conta.
    LoginRequired,
    /// O Agent ainda não leu a conta deste computador: não é o mesmo que não
    /// haver conta.
    AccountUnread,
    /// O domínio mudou depois de ter sido carregado.
    Changed,
    /// Não dá para entrar na conta com a chave deste computador.
    KeyLost(KeyState),
}

impl fmt::Display for ApiError {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        f.write_str(match self {
            Self::Offline => "O Agent não está em execução.",
            Self::Timeout => {
                "O Agent demorou demais para responder. Espere um pouco e confira antes de tentar de novo."
            }
            Self::Refused(text) => text,
            Self::Unexpected => {
                "A resposta não foi a esperada. Veja se o BuscaLogo Agent deste computador está atualizado."
            }
            Self::LoginRequired => "Entre em Minha conta e tente de novo.",
            Self::AccountUnread => {
                "Não foi possível consultar a conta. Espere um pouco e tente de novo."
            }
            Self::Changed => "Este domínio mudou em outro lugar. Confira e salve de novo.",
            Self::KeyLost(KeyState::Damaged) => {
                "A chave desta conta está danificada neste computador. Recupere a conta com a cópia de segurança."
            }
            Self::KeyLost(KeyState::Foreign) => {
                "A chave guardada neste computador é de outra conta. Recupere a sua com a cópia de segurança."
            }
            Self::KeyLost(KeyState::Unregistered) => {
                "Há uma chave neste computador sem a conta dela. Recupere a conta com a cópia de segurança."
            }
            Self::KeyLost(_) => {
                "A chave desta conta não está neste computador. Recupere a conta com a cópia de segurança."
            }
        })
    }
}

impl From<ureq::Error> for ApiError {
    fn from(e: ureq::Error) -> Self {
        eprintln!("API local: {e}");
        match e {
            ureq::Error::Timeout(_) => Self::Timeout,
            ureq::Error::Io(_) | ureq::Error::ConnectionFailed | ureq::Error::HostNotFound => Self::Offline,
            _ => Self::Unexpected,
        }
    }
}

use crate::secret::{Backup, Password};

type Result<T> = std::result::Result<T, ApiError>;

/// Traduz a explicação do Agent. O que tiver cara de mensagem técnica vira
/// uma frase genérica; o original vai para o terminal.
fn explain(code: u16, raw: &str) -> ApiError {
    const KNOWN: &[(&str, &str)] = &[
        ("usuário ou senha inválidos", "O usuário ou a senha não conferem."),
        ("username já está em uso", "Esse nome de usuário já existe neste computador."),
        ("backup inválido", "Esse arquivo não é uma cópia de segurança do BuscaLogo Agent."),
        ("privateKey inválida", "Esse arquivo está danificado. Tente outra cópia."),
        ("a chave dentro deste backup está danificada", "Esse arquivo está danificado. Tente outra cópia."),
        ("não é a da conta indicada", "A chave desse arquivo não é da conta dele. Tente outra cópia."),
        (
            "a senha dele está escondida",
            "O programa deste endereço usa uma senha que esta janela não mostra. Faça a mudança no painel completo, escrevendo a senha de novo.",
        ),
        ("já está sendo reparado", REPAIRING),
        ("já registrado", "Esse nome já tem dono."),
        ("não é o dono", "Esse domínio não é seu."),
        ("rate limit", "Você já registrou muitos nomes na última hora. Espere um pouco e tente de novo."),
        ("sem AAAA", "Este computador ainda não entrou na rede BuscaLogo. Espere um pouco e tente de novo."),
        ("domínio inválido", "Use só letras sem acento, números e hífen."),
        ("não registrado", "Esse domínio não está registrado."),
        ("sem autorização do emissor", "O registro de domínios não autorizou esse nome."),
        ("exit status 126", "A senha de administrador não foi confirmada, e a mudança não foi concluída."),
        (
            "exit status 127",
            "Este computador não conseguiu pedir a senha de administrador. Abra o BuscaLogo Agent pelo menu de programas e tente de novo.",
        ),
        ("signal: killed", "O tempo para confirmar a senha de administrador acabou. Tente de novo."),
        ("setcap indisponível", "Este sistema não permite ativar os sites .bl e .lo por aqui."),
        ("como Administrador", "Para isso, o BuscaLogo Agent precisa estar aberto como Administrador."),
        (
            ":53 ocupada",
            "Outro programa deste computador já cuida dos endereços da internet. Feche-o e tente de novo.",
        ),
        (
            "rootCA.pem indisponível",
            "O Agent ainda não tem o certificado para instalar. Espere ele entrar na rede e tente de novo.",
        ),
        ("atualizações desabilitadas", "As atualizações estão desligadas nas configurações do Agent."),
        ("atualizações não disponíveis", "Este programa não se atualiza por aqui."),
        (
            "nenhuma atualização disponível",
            "A versão nova não está mais disponível. Espere a próxima verificação.",
        ),
        ("atualização automática só", "Nesta instalação, a versão nova é baixada e instalada à mão."),
        ("sha256", "O arquivo baixado está incompleto ou foi alterado, e não foi instalado. Tente de novo."),
        ("conta indisponível", "As contas não estão disponíveis neste programa."),
        ("registry desabilitado", "O registro de domínios está desligado neste computador."),
    ];
    const TECHNICAL: &[&str] = &[
        "{",
        "}",
        "<",
        "://",
        "/",
        "dial",
        "tcp",
        "json",
        "JSON",
        "EOF",
        "want ",
        "panic",
        "context",
        "\n",
        "exit status",
        "systemd",
        "sistema:",
        "autostart:",
        "HTTP ",
    ];
    let raw = raw.trim();
    if raw.contains("nonce inválido") {
        return ApiError::Changed;
    }
    // O primeiro texto é o das versões até a 0.1.33.
    if raw.contains("não corresponde à conta") || raw.contains("neste computador é de outra conta") {
        return ApiError::KeyLost(KeyState::Foreign);
    }
    // Antes do 401, que também é a resposta a uma senha errada.
    if let Some((_, text)) = KNOWN.iter().find(|(part, _)| raw.contains(*part)) {
        return ApiError::Refused((*text).to_owned());
    }
    if code == 401 || raw.contains("faça login") {
        return ApiError::LoginRequired;
    }
    if raw.is_empty() || raw.chars().count() > 200 || TECHNICAL.iter().any(|t| raw.contains(t)) {
        eprintln!("API local: erro {code}: {raw}");
        return ApiError::Refused(GENERIC.to_owned());
    }
    ApiError::Refused(sentence(raw))
}

/// Primeira letra maiúscula, exceto em um nome como `loja.bl`, e ponto final.
fn sentence(text: &str) -> String {
    let mut out = text.to_owned();
    let first = text.split_whitespace().next().unwrap_or_default();
    if !first.trim_end_matches('.').contains('.') {
        let mut chars = text.chars();
        out = chars.next().map(|c| c.to_uppercase().collect()).unwrap_or_default();
        out.push_str(chars.as_str());
    }
    if !out.ends_with(['.', '!', '?', '…']) {
        out.push('.');
    }
    out
}

/// Escapa um trecho de URL.
fn encode(text: &str) -> String {
    text.bytes().fold(String::new(), |mut out, b| {
        if b.is_ascii_alphanumeric() || b"-._~".contains(&b) {
            out.push(b as char);
        } else {
            out.push_str(&format!("%{b:02X}"));
        }
        out
    })
}

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum Repair {
    Done,
    /// O próprio Agent já estava reparando.
    Already,
}

/// Sessão da conta. Sem `Debug`, para nunca aparecer em log.
struct Session(String);

/// A conta e, se houver, a sessão que assina os pedidos.
struct Identity {
    account: Account,
    session: Option<Session>,
}

pub struct Client {
    base: String,
    agent: Agent,
}

/// Aceita só `http://` com endereço deste computador.
pub fn normalize_base(input: &str) -> std::result::Result<String, String> {
    let input = input.trim().trim_end_matches('/');
    let uri: Option<Uri> = input.parse().ok();
    let host = uri.as_ref().and_then(Uri::host).map(|h| h.trim_matches(['[', ']']).to_owned());
    let local = host
        .is_some_and(|h| h == "localhost" || h.parse::<std::net::IpAddr>().is_ok_and(|ip| ip.is_loopback()));
    let root = uri.as_ref().is_some_and(|u| matches!(u.path(), "" | "/") && u.query().is_none());
    if !local || !root || !input.starts_with("http://") {
        return Err(format!(
            "endereço inválido: {input} (use um endereço deste computador, como http://127.0.0.1:9970)"
        ));
    }
    Ok(input.to_owned())
}

impl Client {
    /// `base` já normalizado por [`normalize_base`].
    pub fn new(base: String) -> Self {
        let agent = Agent::config_builder()
            .http_status_as_error(false)
            // Um proxy do sistema não alcança este computador.
            .proxy(None)
            .max_redirects(0)
            // Sem conexões guardadas: um Agent reiniciado as deixaria mortas.
            .max_idle_connections(0)
            .build();
        Self { base, agent: agent.into() }
    }

    pub fn base(&self) -> &str {
        &self.base
    }

    fn read<T: DeserializeOwned>(mut response: Response<ureq::Body>) -> Result<T> {
        let code = response.status().as_u16();
        // O estado geral traz senhas internas do Agent: a resposta bruta é
        // apagada da memória e nunca vai para o log.
        let body = Zeroizing::new(response.body_mut().with_config().limit(MAX_BODY).read_to_vec()?);
        if !(200..300).contains(&code) {
            let error = serde_json::from_slice::<Value>(&body).ok();
            let flag = |name: &str| error.as_ref().is_some_and(|v| v[name] == true);
            if flag("chave_ausente") {
                let damaged = flag("chave_danificada");
                return Err(ApiError::KeyLost(if damaged { KeyState::Damaged } else { KeyState::Missing }));
            }
            if flag("conta_existente") {
                let working = error.as_ref().is_some_and(|v| v["chave"] == "ok");
                return Err(ApiError::Refused(if working { WORKING } else { HAS_ACCOUNT }.into()));
            }
            let text = error.as_ref().and_then(|v| v["error"].as_str()).unwrap_or_default();
            return Err(explain(code, text));
        }
        serde_json::from_slice(&body).map_err(|e| {
            // O texto do erro poderia citar um valor da resposta.
            eprintln!("API local: resposta ilegível ({:?}, coluna {})", e.classify(), e.column());
            ApiError::Unexpected
        })
    }

    fn get<T: DeserializeOwned>(&self, path: &str, timeout: Duration) -> Result<T> {
        let request = self.agent.get(format!("{}{path}", self.base));
        Self::read(request.config().timeout_global(Some(timeout)).build().call()?)
    }

    fn post<T: DeserializeOwned>(
        &self,
        path: &str,
        body: &Value,
        session: Option<&Session>,
        timeout: Duration,
    ) -> Result<T> {
        let mut request = self.agent.post(format!("{}{path}", self.base));
        if let Some(Session(token)) = session {
            request = request.header("Cookie", format!("{SESSION_COOKIE}={token}"));
        }
        Self::read(request.config().timeout_global(Some(timeout)).build().send_json(body)?)
    }

    /// Envia uma senha: o corpo é apagado da memória depois.
    fn post_secret(&self, path: &str, body: &Zeroizing<Vec<u8>>) -> Result<Account> {
        let request = self.agent.post(format!("{}{path}", self.base)).content_type("application/json");
        let request = request.config().timeout_global(Some(SLOW)).build();
        Self::read::<AccountReply>(request.send(&body[..])?).map(|r| r.me)
    }

    // ----------------------------------------------------------- consultas

    pub fn status(&self) -> Result<Status> {
        let status: Status = self.get("/api/status", QUICK)?;
        // Outro programa nessa porta também poderia responder JSON.
        if status.version.is_empty() { Err(ApiError::Unexpected) } else { Ok(status) }
    }

    pub fn mesh(&self) -> Result<Mesh> {
        self.get::<MeshReply>("/api/yggdrasil/info", QUICK).map(|r| r.info)
    }

    pub fn update(&self) -> Result<Update> {
        self.get("/api/update/status", QUICK)
    }

    /// Como o BuscaLogo DNS cuida das próprias atualizações.
    pub fn self_update(&self) -> Result<SelfUpdate> {
        self.get("/api/dns-update/status", QUICK)
    }

    pub fn account(&self) -> Result<Account> {
        self.identity().map(|i| i.account)
    }

    /// O Agent diz que não há conta também quando não conseguiu procurar, como
    /// logo depois de ligar, com o banco de dados ainda abrindo.
    fn identity(&self) -> Result<Identity> {
        let found = self.ask_identity()?;
        if found.account.found() || !found.account.in_database() {
            return Ok(found);
        }
        if !self.get::<DatabaseReply>("/api/couchdb/info", QUICK)?.info.readable() {
            return Err(ApiError::AccountUnread);
        }
        // O banco pode ter aberto entre as duas consultas.
        self.ask_identity()
    }

    /// O Agent entrega o cookie da sessão aberta junto com os dados da conta.
    fn ask_identity(&self) -> Result<Identity> {
        let request = self.agent.get(format!("{}/api/account/me", self.base));
        let response = request.config().timeout_global(Some(QUICK)).build().call()?;
        let session = response
            .headers()
            .get_all("set-cookie")
            .iter()
            .filter_map(|v| v.to_str().ok())
            .filter_map(|v| v.split(';').next()?.trim().strip_prefix(SESSION_COOKIE)?.strip_prefix('='))
            .find(|v| !v.is_empty())
            .map(|v| Session(v.to_owned()));
        let account = Self::read::<AccountAnswer>(response)?.account().ok_or(ApiError::AccountUnread)?;
        Ok(Identity { account, session })
    }

    /// Todos os domínios da rede que este computador conhece.
    pub fn domains(&self) -> Result<Vec<DomainRecord>> {
        self.get::<RegistryList>("/api/registry", QUICK).map(|r| r.domains)
    }

    pub fn sites(&self) -> Result<Vec<SiteEntry>> {
        self.get::<SiteList>("/api/sites", QUICK).map(|r| r.sites)
    }

    pub fn certificate(&self) -> Result<Certificate> {
        self.get("/api/ca/status", QUICK)
    }

    /// Pergunta ao registro de domínios a situação de um nome.
    pub fn lookup(&self, domain: &str) -> Result<Availability> {
        let path = format!("/api/dominios/consulta?nome={}", encode(domain));
        self.get::<LookupReply>(&path, SLOW).map(|r| r.situacao)
    }

    // --------------------------------------------------------------- conta

    /// Cria a conta deste computador e entra nela.
    ///
    /// Até a versão 0.1.33 o Agent grava a chave nova por cima da que existir,
    /// e os domínios da conta antiga ficariam sem dono: com uma conta aqui,
    /// nada é enviado.
    pub fn create_account(&self, username: &str, password: &Password) -> Result<Account> {
        let now = self.account()?;
        if now.account_disabled {
            return Err(ApiError::Refused("As contas não estão disponíveis neste programa.".into()));
        }
        if now.key == KeyState::Unregistered {
            return Err(ApiError::KeyLost(now.key));
        }
        if now.has_account || now.logged_in {
            return Err(ApiError::Refused(HAS_ACCOUNT.into()));
        }
        self.post_secret("/api/account/register", &credentials(username, password, Creation::First))
    }

    /// Cria outra conta no lugar da que não pode ser usada. `seen` é a situação
    /// da chave no aviso que a pessoa leu e confirmou.
    pub fn replace_account(&self, username: &str, password: &Password, seen: KeyState) -> Result<Account> {
        // A cópia de segurança pode ter sido recuperada por outra janela.
        let now = self.account()?.key;
        if !now.unusable() {
            return Err(ApiError::Refused(WORKING.into()));
        }
        if now.lost() != seen.lost() {
            return Err(ApiError::Refused(
                "A situação da chave mudou, e nada foi trocado. Leia o aviso e confirme de novo.".into(),
            ));
        }
        let kind = if now.lost() { Creation::KeyLost } else { Creation::Replace };
        self.post_secret("/api/account/register", &credentials(username, password, kind))
    }

    pub fn sign_in(&self, username: &str, password: &Password) -> Result<Account> {
        self.post_secret("/api/account/login", &credentials(username, password, Creation::First))
    }

    pub fn sign_out(&self) -> Result<Account> {
        let Identity { mut account, session } = self.identity()?;
        self.post::<Value>("/api/account/logout", &json!({}), session.as_ref(), QUICK)?;
        account.logged_in = false;
        account.user = Default::default();
        Ok(account)
    }

    /// Recupera a conta da cópia de segurança, com uma senha nova. `replace`:
    /// a pessoa aceitou trocar a conta que já está neste computador.
    pub fn restore(&self, backup: &Backup, password: &Password, replace: bool) -> Result<Account> {
        if let Some(problem) = password.problem() {
            return Err(ApiError::Refused(problem.into()));
        }
        let replaces = match self.account() {
            // Sem saber da conta, a pessoa confirma como se houvesse uma.
            Err(ApiError::AccountUnread) => true,
            other => other?.replaceable(),
        };
        if replaces && !replace {
            return Err(ApiError::Refused("Confirme a troca da conta deste computador.".into()));
        }
        let mut body = Zeroizing::new(Vec::with_capacity(backup.json().len() + 1024));
        body.extend_from_slice(b"{\"backup\":");
        body.extend_from_slice(backup.json());
        body.extend_from_slice(b",\"password\":");
        write_json(&mut body, password.get());
        body.push(b'}');
        self.post_secret("/api/account/import", &body)
    }

    /// A cópia de segurança da conta aberta, com a chave.
    pub fn export_backup(&self) -> Result<Backup> {
        let mut request = self.agent.get(format!("{}/api/account/export", self.base));
        if let Some(Session(token)) = self.identity()?.session {
            request = request.header("Cookie", format!("{SESSION_COOKIE}={token}"));
        }
        let mut response = request.config().timeout_global(Some(SLOW)).build().call()?;
        if !response.status().is_success() {
            return Self::read::<Value>(response).and(Err(ApiError::Unexpected));
        }
        let body = Zeroizing::new(response.body_mut().with_config().limit(MAX_BODY).read_to_vec()?);
        Backup::parse(body).map_err(|_| {
            ApiError::Refused(
                "O Agent não entregou uma cópia completa. Nada foi salvo; tente de novo.".into(),
            )
        })
    }

    // ------------------------------------------------------------ mudanças

    fn signer(&self) -> Result<(Account, Session)> {
        let Identity { account, session } = self.identity()?;
        match session {
            Some(session) if account.logged_in => Ok((account, session)),
            _ => Err(ApiError::LoginRequired),
        }
    }

    /// Registra o nome, apontado para este computador.
    pub fn register(&self, domain: &str) -> Result<()> {
        let (account, session) = self.signer()?;
        let body = json!({ "domain": domain });
        let reply: RegisterReply = self.post("/api/registry/register", &body, Some(&session), SLOW)?;
        // O emissor devolve o registro original a quem já foi dono; depois de
        // uma transferência ele não vale mais.
        if owns(&account, &reply.record) {
            Ok(())
        } else {
            Err(ApiError::Refused(format!("{domain} já tem dono.")))
        }
    }

    /// Confere se o domínio continua como foi carregado.
    pub fn check_version(&self, record: &DomainRecord) -> Result<()> {
        let now = self.domains()?.into_iter().find(|d| d.domain == record.domain);
        match now {
            Some(d) if d.nonce == record.nonce && d.owner == record.owner => Ok(()),
            _ => Err(ApiError::Changed),
        }
    }

    /// Troca endereços e subdomínios do domínio com uma só assinatura.
    pub fn save_dns(&self, record: &DomainRecord) -> Result<()> {
        let (_, session) = self.signer()?;
        let body = json!({
            "domain": record.domain,
            "aaaa": record.aaaa,
            "a": record.a,
            "txt": record.txt,
            "ttl": record.ttl,
        });
        let path = format!("/api/registry/{}/update", encode(&record.domain));
        self.post::<Value>(&path, &body, Some(&session), SLOW).map(drop)
    }

    /// Cria ou troca o programa que atende um endereço.
    pub fn save_proxy(&self, host: &str, target: &str, enabled: bool) -> Result<()> {
        let body = json!({ "host": host, "type": "proxy", "upstream": target, "enabled": enabled });
        self.post::<Value>("/api/sites", &body, None, SLOW).map(drop)
    }

    // ------------------------------------------------------------- ajustes

    /// Um pedido sem dados, como os botões do painel HTML fazem.
    fn act<T: DeserializeOwned>(&self, path: &str, timeout: Duration) -> Result<T> {
        // Com a API aberta para a rede, o Agent exige a sessão.
        let session = self.identity().ok().and_then(|i| i.session);
        self.post(path, &json!({}), session.as_ref(), timeout)
    }

    /// Faz o computador usar, ou deixar de usar, o DNS do BuscaLogo. Devolve se
    /// ele ficou como pedido.
    pub fn set_dns(&self, on: bool) -> Result<bool> {
        let path = if on { "/api/dns/enable-system" } else { "/api/dns/disable-system" };
        let reply: DnsReply = self.act(path, PASSWORD)?;
        Ok(reply.system.uses_buscalogo_dns == on)
    }

    /// Instala o certificado do BuscaLogo. Devolve se o sistema e se todos os
    /// navegadores encontrados o aceitaram.
    pub fn install_trust(&self) -> Result<(bool, bool)> {
        let reply: TrustReply = self.act("/api/ca/install-trust", PASSWORD)?;
        let system = reply.system_trust_installed && reply.system_warning.is_empty();
        Ok((system, reply.browsers_warning.is_empty()))
    }

    /// Pede ao Agent para encerrar.
    pub fn shut_down(&self) -> Result<()> {
        self.act::<serde_json::Value>("/api/shutdown", QUICK).map(drop)
    }

    /// Repara o banco de dados em que o Agent guarda a conta. Não a apaga.
    pub fn repair_database(&self) -> Result<Repair> {
        match self.act::<Value>("/api/couchdb/repair", REPAIR) {
            Ok(_) => Ok(Repair::Done),
            Err(ApiError::Refused(text)) if text == REPAIRING => Ok(Repair::Already),
            // Só com a API aberta para a rede e uma janela que ele não reconhece.
            // Entrar na conta, sem o banco, não é possível.
            Err(ApiError::LoginRequired) => Err(ApiError::Refused(
                "O Agent não aceitou o pedido desta janela. Reinicie o computador.".into(),
            )),
            Err(e) => Err(e),
        }
    }

    pub fn set_autostart(&self, on: bool) -> Result<bool> {
        let path = if on { "/api/autostart/enable" } else { "/api/autostart/disable" };
        Ok(self.act::<AutostartReply>(path, QUICK)?.enabled == on)
    }

    /// Baixa a versão nova. Só responde no fim; o andamento está em
    /// [`Client::update`].
    pub fn download_update(&self) -> Result<Update> {
        self.act("/api/update/download", DOWNLOAD)
    }

    /// Instala o que foi baixado. Depois o Agent reinicia, às vezes antes de
    /// responder.
    pub fn install_update(&self) -> Result<Update> {
        self.act("/api/update/install", PASSWORD)
    }

    pub fn remove_site(&self, host: &str) -> Result<()> {
        let request = self.agent.delete(format!("{}/api/sites/{}", self.base, encode(host)));
        Self::read::<Value>(request.config().timeout_global(Some(SLOW)).build().call()?).map(drop)
    }
}

/// O que criar a conta faz com a que já estiver neste computador.
#[derive(Clone, Copy)]
enum Creation {
    /// Nada: o Agent recusa se houver uma.
    First,
    /// Toma o lugar dela.
    Replace,
    /// Toma o lugar dela só se a chave estiver mesmo perdida: o Agent confere
    /// de novo na hora da troca.
    KeyLost,
}

fn credentials(username: &str, password: &Password, creation: Creation) -> Zeroizing<Vec<u8>> {
    // Com folga: ao crescer, o vetor deixaria cópias da senha para trás.
    let mut body = Zeroizing::new(Vec::with_capacity(username.len() * 6 + 1024));
    body.extend_from_slice(b"{\"username\":");
    write_json(&mut body, username);
    body.extend_from_slice(b",\"password\":");
    write_json(&mut body, password.get());
    body.extend_from_slice(match creation {
        Creation::First => b"",
        Creation::Replace => b",\"substituir_conta\":true",
        Creation::KeyLost => b",\"substituir_conta\":true,\"chave_perdida\":true",
    });
    body.push(b'}');
    body
}

fn write_json(body: &mut Vec<u8>, text: &str) {
    // Escrever um texto em um vetor não falha.
    let _ = serde_json::to_writer(body, text);
}

/// O registro pertence à conta? A conta guarda a chave em hexadecimal, e o
/// registro, em base64.
pub fn owns(account: &Account, record: &DomainRecord) -> bool {
    let key = &account.user.public_key;
    !key.is_empty() && hex_to_base64(key).is_some_and(|k| k == record.owner)
}

fn hex_to_base64(hex: &str) -> Option<String> {
    const TABLE: &[u8; 64] = b"ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/";
    if !hex.is_ascii() || !hex.len().is_multiple_of(2) {
        return None;
    }
    let bytes: Option<Vec<u8>> =
        (0..hex.len()).step_by(2).map(|i| u8::from_str_radix(&hex[i..i + 2], 16).ok()).collect();
    let mut out = String::new();
    for chunk in bytes?.chunks(3) {
        let n = chunk.iter().fold(0u32, |n, b| n << 8 | u32::from(*b)) << (8 * (3 - chunk.len()));
        for i in 0..4 {
            let c = TABLE[(n >> (18 - 6 * i) & 63) as usize] as char;
            out.push(if i <= chunk.len() { c } else { '=' });
        }
    }
    Some(out)
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn so_aceita_o_agent_deste_computador() {
        assert_eq!(normalize_base(" http://127.0.0.1:9970/ ").unwrap(), "http://127.0.0.1:9970");
        assert!(normalize_base("http://localhost:1234").is_ok());
        assert!(normalize_base("http://[::1]:1234").is_ok());
        for bad in
            ["", "127.0.0.1:9970", "https://127.0.0.1:9970", "http://192.168.0.2:9970", "http://127.0.0.1/x"]
        {
            assert!(normalize_base(bad).is_err(), "{bad}");
        }
    }

    #[test]
    fn converte_a_chave() {
        assert_eq!(hex_to_base64("4d616e").as_deref(), Some("TWFu"));
        assert_eq!(hex_to_base64("4d61").as_deref(), Some("TWE="));
        assert_eq!(hex_to_base64("4d").as_deref(), Some("TQ=="));
        assert_eq!(hex_to_base64("4"), None);
        assert_eq!(hex_to_base64("zz"), None);
        assert_eq!(hex_to_base64("éé"), None);
    }

    #[test]
    fn mensagem_tecnica_nao_chega_na_tela() {
        let text = |code, raw| explain(code, raw).to_string();
        assert_eq!(text(500, "dial tcp [200::1]:80: i/o timeout"), GENERIC);
        assert_eq!(text(400, r#"{"x":1}"#), GENERIC);
        assert_eq!(text(502, ""), GENERIC);
        assert_eq!(text(400, "padaria.bl já tem dono"), "padaria.bl já tem dono.");
        assert_eq!(text(400, "domínio já registrado (First-Valid-Wins)"), "Esse nome já tem dono.");
        assert_eq!(explain(400, "nonce inválido: want 2 got 3"), ApiError::Changed);
        assert_eq!(explain(401, "faça login"), ApiError::LoginRequired);
        assert_eq!(
            text(502, "o registro de domínios está fora do ar; tente mais tarde"),
            "O registro de domínios está fora do ar; tente mais tarde."
        );
    }
}
