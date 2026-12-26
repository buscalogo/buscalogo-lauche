//! Agent simulado: um servidor HTTP mínimo com as rotas que o app usa.
//!
//! É o único destino das operações que mudam alguma coisa. Guarda os pedidos
//! recebidos, para os testes conferirem o que foi enviado.

use std::io::{BufRead, BufReader, Read, Write};
use std::net::{TcpListener, TcpStream};
use std::sync::{Arc, Mutex, MutexGuard, PoisonError};
use std::time::{Duration, Instant};

use serde_json::{Value, json};

pub const ENDERECO: &str = "202:1111:2222:3333::1";
pub const OUTRO: &str = "201:aaaa:bbbb:cccc::2";
/// "Man" e "Mao" em base64: as chaves dos donos.
const DONO: &str = "TWFu";
const OUTRO_DONO: &str = "TWFv";
pub const SESSAO: &str = "sessao-de-teste";

#[derive(Clone, Debug, PartialEq)]
pub struct Pedido {
    pub metodo: String,
    pub caminho: String,
    pub corpo: Value,
    pub cookie: String,
}

pub struct Estado {
    pub conectado: bool,
    pub dns: bool,
    /// Há alguém na conta?
    pub conta: bool,
    /// A conta deste computador: usuário e senha.
    pub cadastro: Option<(String, String)>,
    /// O que o Agent diz da chave de uma conta fechada. `None` imita a versão
    /// 0.1.33: sem o campo, sem recusas e com as senhas à vista.
    pub chave: Option<&'static str>,
    /// "couchdb" no Linux e "file" no Windows. `None`: o Agent não diz.
    pub guarda: Option<&'static str>,
    /// Fora do ar, o Agent não encontra a conta e responde que não há nenhuma.
    pub banco: bool,
    /// A partir da 0.1.35 o Agent diz quando não conseguiu consultar a conta, e
    /// `setup_required` fica falso se houver uma chave.
    pub sabe_que_nao_sabe: bool,
    /// O Agent não reconhece esta janela como o painel deste computador.
    pub estranho: bool,
    /// Quem responde é o BuscaLogo DNS: só rede e DNS, com as outras rotas fechadas.
    pub cliente_leve: bool,
    /// O BuscaLogo DNS se atualiza sozinho? `None`: ele não informa.
    pub autoatualiza: Option<bool>,
    pub atualizacao: bool,
    pub versao: &'static str,
    /// Esta instalação se atualiza sozinha?
    pub instalavel: bool,
    /// O Agent acabou de abrir e ainda não procurou uma versão nova.
    pub sem_verificar: bool,
    /// "idle", "downloading", "ready"…
    pub andamento: &'static str,
    pub baixado: u8,
    /// Depois de instalar, some por este tempo e volta na versão nova. `None`
    /// imita o Agent que instala mas não reinicia.
    pub reinicio: Option<Duration>,
    /// Até quando ninguém atende.
    pub fora_ate: Option<Instant>,
    /// Derruba a conexão desta rota depois de fazer o que foi pedido.
    pub cai_em: Option<&'static str>,
    pub iniciar_sozinho: bool,
    pub sistema: &'static str,
    pub https: bool,
    pub porta_https: u16,
    /// Pastas em que o certificado foi encontrado.
    pub navegadores: Vec<&'static str>,
    /// Aviso do Agent ao instalar o certificado nos navegadores.
    pub aviso_navegadores: &'static str,
    /// Responde este erro (código e corpo) às rotas que começam com o texto.
    pub falhas: Vec<(&'static str, u16, String)>,
    /// Demora antes de cada resposta.
    pub demora: Duration,
    /// Quanto o reparo do banco leva.
    pub reparo: Duration,
    pub dominios: Vec<Value>,
    pub sites: Vec<Value>,
    pub certificado: Vec<String>,
    /// Quando o certificado vence.
    pub validade: String,
    /// O computador confia nos certificados do BuscaLogo?
    pub confianca: bool,
    pub pedidos: Vec<Pedido>,
}

pub struct Servidor {
    #[allow(dead_code)]
    pub url: String,
    estado: Arc<Mutex<Estado>>,
}

pub fn dominio(nome: &str, txt: &[&str]) -> Value {
    json!({ "domain": nome, "owner": DONO, "aaaa": [ENDERECO], "txt": txt, "ttl": 300, "nonce": 1 })
}

impl Servidor {
    /// Um Agent conectado, com conta e sem domínios.
    #[allow(dead_code)]
    pub fn novo() -> Self {
        Self::em("127.0.0.1:0")
    }

    pub fn em(endereco: &str) -> Self {
        let ouvinte = TcpListener::bind(endereco).unwrap();
        let url = format!("http://{}", ouvinte.local_addr().unwrap());
        let alheio =
            json!({ "domain": "ocupado.bl", "owner": OUTRO_DONO, "aaaa": [OUTRO], "ttl": 300, "nonce": 0 });
        let estado = Arc::new(Mutex::new(Estado {
            conectado: true,
            dns: true,
            conta: true,
            cadastro: Some(("ana".into(), "senha-da-ana".into())),
            chave: Some("ok"),
            guarda: Some("couchdb"),
            banco: true,
            sabe_que_nao_sabe: false,
            estranho: false,
            cliente_leve: false,
            autoatualiza: Some(true),
            atualizacao: false,
            versao: "0.1.30",
            instalavel: true,
            sem_verificar: false,
            andamento: "idle",
            baixado: 0,
            reinicio: Some(Duration::from_millis(500)),
            fora_ate: None,
            cai_em: None,
            iniciar_sozinho: false,
            sistema: "linux",
            https: true,
            porta_https: 443,
            navegadores: vec!["/home/ana/.pki/nssdb", "/home/ana/.mozilla/firefox/abc.default"],
            aviso_navegadores: "",
            falhas: Vec::new(),
            demora: Duration::ZERO,
            reparo: Duration::ZERO,
            dominios: vec![alheio],
            sites: Vec::new(),
            certificado: Vec::new(),
            validade: "2099-12-31T10:00:00Z".into(),
            confianca: true,
            pedidos: Vec::new(),
        }));
        let compartilhado = estado.clone();
        std::thread::spawn(move || {
            for conexao in ouvinte.incoming().flatten() {
                let estado = compartilhado.clone();
                std::thread::spawn(move || atender(conexao, &estado));
            }
        });
        Self { url, estado }
    }

    pub fn estado(&self) -> MutexGuard<'_, Estado> {
        self.estado.lock().unwrap_or_else(PoisonError::into_inner)
    }

    /// Só os pedidos que mudam algo, na ordem.
    #[allow(dead_code)]
    pub fn mudancas(&self) -> Vec<Pedido> {
        self.estado().pedidos.iter().filter(|p| p.metodo != "GET").cloned().collect()
    }
}

fn atender(conexao: TcpStream, estado: &Mutex<Estado>) -> Option<()> {
    let mut leitor = BufReader::new(conexao.try_clone().ok()?);
    let mut linha = String::new();
    leitor.read_line(&mut linha).ok()?;
    let mut partes = linha.split_whitespace().map(str::to_owned);
    let (metodo, caminho) = (partes.next()?, partes.next()?);
    let (mut tamanho, mut cookie) = (0, String::new());
    loop {
        let mut cabecalho = String::new();
        leitor.read_line(&mut cabecalho).ok()?;
        let Some((nome, valor)) = cabecalho.trim().split_once(':') else { break };
        match nome.to_ascii_lowercase().as_str() {
            "content-length" => tamanho = valor.trim().parse().ok()?,
            "cookie" => cookie = valor.trim().to_owned(),
            _ => {}
        }
    }
    let mut corpo = vec![0; tamanho];
    leitor.read_exact(&mut corpo).ok()?;
    let corpo = serde_json::from_slice(&corpo).unwrap_or(Value::Null);
    let pedido = Pedido { metodo, caminho, corpo, cookie };

    let demora = estado.lock().unwrap_or_else(PoisonError::into_inner).demora;
    std::thread::sleep(demora);
    if pedido.caminho == "/api/couchdb/repair" {
        let reparo = estado.lock().unwrap_or_else(PoisonError::into_inner).reparo;
        std::thread::sleep(reparo);
    }
    if pedido.caminho == "/api/update/download" {
        baixar(estado);
    }
    let mut estado = estado.lock().unwrap_or_else(PoisonError::into_inner);
    if estado.fora_ate.is_some_and(|t| Instant::now() < t) {
        return None;
    }
    estado.pedidos.push(pedido.clone());
    let falha = estado.falhas.iter().find(|(rota, ..)| pedido.caminho.starts_with(rota)).cloned();
    let (codigo, resposta) = match falha {
        Some((_, codigo, texto)) => (codigo, texto),
        None => {
            let (codigo, valor) = responder(&mut estado, &pedido);
            (codigo, valor.to_string())
        }
    };
    if estado.cai_em.is_some_and(|rota| pedido.caminho == rota) {
        return None;
    }
    let sessao =
        if pedido.caminho == "/api/account/me" && estado.conta && !estado.cliente_leve && !estado.estranho {
            format!("Set-Cookie: bl_account_session={SESSAO}; Path=/; HttpOnly\r\n")
        } else {
            String::new()
        };
    drop(estado);
    let mut conexao = conexao;
    write!(
        conexao,
        "HTTP/1.1 {codigo} X\r\nContent-Type: application/json\r\n{sessao}Content-Length: {}\r\nConnection: close\r\n\r\n{resposta}",
        resposta.len()
    )
    .ok()
}

/// Baixa aos poucos, com o Agent respondendo às outras consultas.
fn baixar(estado: &Mutex<Estado>) {
    for parte in 0..=4 {
        {
            let mut e = estado.lock().unwrap_or_else(PoisonError::into_inner);
            if e.falhas.iter().any(|(rota, ..)| *rota == "/api/update/download") {
                return;
            }
            (e.andamento, e.baixado) = ("downloading", parte * 25);
        }
        std::thread::sleep(Duration::from_millis(350));
    }
}

fn atualizacao(e: &Estado) -> Value {
    let agora = std::time::SystemTime::now().duration_since(std::time::UNIX_EPOCH).unwrap_or_default();
    json!({
        "current": e.versao, "latest": if e.atualizacao { "0.1.31" } else if e.andamento == "error" || e.sem_verificar { "" } else { e.versao },
        "available": e.atualizacao, "state": e.andamento, "progress": e.baixado,
        "last_check": agora.as_millis() as u64 - 3_600_000, "can_install": e.instalavel,
        "release_url": "https://github.com/exemplo/buscalogo/releases/tag/v0.1.31",
    })
}

/// O que o BuscaLogo DNS recusa, como em `internal/api/profile.go`.
fn fechada_no_leve(p: &Pedido) -> bool {
    const FECHADAS: [&str; 8] = [
        "/api/account/",
        "/api/scraper/",
        "/api/couchdb/",
        "/api/p2p/",
        "/api/sites",
        "/api/web/",
        "/api/extension/",
        "/api/registry/register",
    ];
    const MUDAM: [&str; 4] =
        ["/api/ca/install-trust", "/api/dns/", "/api/service/yggdrasil/", "/api/service/coredns/"];
    let comeca = |lista: &[&str]| lista.iter().any(|rota| p.caminho.starts_with(rota));
    p.caminho != "/api/account/me" && (comeca(&FECHADAS) || p.metodo != "GET" && !comeca(&MUDAM))
}

fn erro(codigo: u16, texto: &str) -> (u16, Value) {
    (codigo, json!({ "error": texto }))
}

fn conta(e: &Estado) -> Value {
    if e.sabe_que_nao_sabe && !e.banco && e.guarda != Some("file") && !e.conta {
        return json!({
            "ok": true, "logged_in": false, "setup_required": false, "login_required": false, "locked": true,
            "conta_indisponivel": true, "error": "o banco de dados da conta ainda não respondeu",
            "server_id": "x", "storage": "couchdb",
        });
    }
    let tem = e.cadastro.is_some() && (e.banco || e.guarda == Some("file"));
    if !tem || e.estranho {
        let mut me = json!({
            "ok": true, "has_account": tem, "logged_in": false,
            "setup_required": !tem && !(e.sabe_que_nao_sabe && e.chave == Some("sem_cadastro")),
            "login_required": tem, "locked": true,
        });
        if let Some(guarda) = e.guarda.filter(|_| !e.estranho) {
            me["storage"] = json!(guarda);
        }
        if e.chave == Some("sem_cadastro") && e.cadastro.is_none() && !e.estranho {
            me["chave"] = json!("sem_cadastro");
        }
        return me;
    }
    let nome = e.cadastro.as_ref().map(|c| c.0.as_str()).unwrap_or_default();
    let usuario = json!({ "username": nome, "displayName": nome, "publicKey": "4d616e" });
    let mut me = json!({
        "ok": true, "has_account": true, "logged_in": e.conta, "login_required": !e.conta,
        "user": if e.conta { usuario } else { Value::Null },
    });
    if let Some(guarda) = e.guarda {
        me["storage"] = json!(guarda);
    }
    if let Some(chave) = e.chave.filter(|c| *c != "sem_cadastro") {
        me["chave"] = json!(if e.conta { "ok" } else { chave });
    }
    me
}

/// `http://ana:segredo@casa` vira `http://ana:***@casa`.
fn mascara(destino: &str) -> String {
    let partes = destino.split_once("://").and_then(|(esquema, resto)| {
        let (login, casa) = resto.split_once('@')?;
        Some(format!("{esquema}://{}:***@{casa}", login.split_once(':')?.0))
    });
    partes.unwrap_or_else(|| destino.to_owned())
}

/// Os sites como as rotas de leitura os mostram.
fn sites(e: &Estado) -> Vec<Value> {
    let mut sites = e.sites.clone();
    for s in sites.iter_mut().filter(|_| e.chave.is_some()) {
        if let Some(destino) = s["upstream"].as_str() {
            s["upstream"] = json!(mascara(destino));
        }
    }
    sites
}

fn responder(e: &mut Estado, p: &Pedido) -> (u16, Value) {
    let servico = |ligado| json!({ "state": if ligado { "running" } else { "stopped" }, "pid": 10 });
    let assinado = p.cookie == format!("bl_account_session={SESSAO}") && e.conta;
    let caminho = p.caminho.as_str();
    match (p.metodo.as_str(), caminho) {
        _ if e.cliente_leve && fechada_no_leve(p) => {
            erro(404, "indisponível no BuscaLogo DNS — instale o Agent completo para usar este recurso")
        }
        ("GET", "/api/update/status") if e.cliente_leve => erro(503, "atualização indisponível"),
        ("GET", "/api/dns-update/status") if e.cliente_leve => match e.autoatualiza {
            Some(ligada) => (
                200,
                json!({ "supported": true, "enabled": ligada, "version": e.versao, "latest": e.versao, "state": "idle" }),
            ),
            None => erro(503, "atualização automática indisponível"),
        },
        ("GET", "/api/status") => (
            200,
            json!({
                "node": { "name": "BuscaLogo Node" }, "version": e.versao, "autostart": e.iniciar_sozinho,
                "web": { "running": true, "tls_running": e.https, "tls_port": e.porta_https },
                "profile": if e.cliente_leve { "dns" } else { "" },
                "dns_mode": if e.dns { "system" } else { "local" },
                "services": { "coredns": servico(true), "yggdrasil": servico(true), "couchdb": servico(true) },
                "system": { "platform": e.sistema, "uses_buscalogo_dns": e.dns },
                "config": {
                    "api": { "listen": "127.0.0.1:9970" }, "web": { "port": 80, "tls": { "port": 443 } },
                    "couchdb": { "port": 5984, "admin_password": "nao-deve-ser-lida" },
                    "registry": { "listen_port": 0 }, "sites": sites(e),
                },
            }),
        ),
        ("GET", "/api/yggdrasil/info") => {
            let vizinhos: Vec<Value> = (0..9)
                // Como na rede de verdade: três dos nove caminhos levam ao mesmo vizinho.
                .map(|i: u64| {
                    let quem = if i > 6 { 6 } else { i };
                    json!({
                        "address": format!("201:aaaa:bbbb::{quem}"),
                        "uptime": if e.conectado { i * 3700 } else { 0 },
                    })
                })
                .collect();
            (
                200,
                json!({ "ok": true, "info": { "reachable": true, "self": { "address": ENDERECO }, "peers": vizinhos } }),
            )
        }
        ("GET", "/api/account/me") if e.cliente_leve => (
            200,
            json!({
                "ok": true, "account_disabled": true, "has_account": false, "locked": false, "logged_in": false,
                "login_required": false, "profile": "dns", "setup_required": false,
            }),
        ),
        ("GET", "/api/account/me") => (200, conta(e)),
        // Com a API aberta para a rede, só com a sessão.
        ("GET", "/api/account/export") if !assinado => erro(401, "faça login para exportar"),
        ("GET", "/api/account/export") => {
            let nome = e.cadastro.as_ref().map(|c| c.0.as_str()).unwrap_or_default();
            let (semente, publica) = ("ab".repeat(32), "cd".repeat(32));
            (
                200,
                json!({
                    "exportVersion": "2.0", "privateKey": format!("{semente}{publica}"),
                    "user": { "id": "7", "username": nome, "publicKey": publica },
                }),
            )
        }
        // O reparo faz o banco responder.
        ("POST", "/api/couchdb/repair") => {
            e.banco = true;
            (200, json!({ "ok": true }))
        }
        ("POST", "/api/shutdown") => {
            e.fora_ate = Some(Instant::now() + Duration::from_secs(3600));
            (200, json!({ "ok": true }))
        }
        ("GET", "/api/couchdb/info") => {
            let bancos = if e.banco { json!(["buscalogo_main"]) } else { Value::Null };
            (200, json!({ "ok": true, "info": { "reachable": e.banco, "databases": bancos } }))
        }
        ("POST", "/api/account/logout") => {
            e.conta = false;
            (200, json!({ "ok": true }))
        }
        ("POST", "/api/account/register" | "/api/account/login" | "/api/account/import") => {
            let texto = |v: &Value| v.as_str().unwrap_or_default().to_owned();
            let (usuario, senha) = (texto(&p.corpo["username"]), texto(&p.corpo["password"]));
            if caminho.ends_with("login") {
                match &e.cadastro {
                    Some((u, s)) if *u == usuario && *s == senha => {}
                    _ => return erro(401, "usuário ou senha inválidos"),
                }
                match e.chave {
                    Some(chave @ ("ausente" | "danificada")) => {
                        let texto =
                            "a chave desta conta não está neste computador; restaure o backup da conta";
                        return (
                            409,
                            json!({ "error": texto, "chave_ausente": true, "chave_danificada": chave == "danificada" }),
                        );
                    }
                    Some("outra") => {
                        return erro(
                            401,
                            "a chave guardada neste computador é de outra conta; para entrar com esta, restaure o backup dela",
                        );
                    }
                    _ => {}
                }
            } else if caminho.ends_with("import") {
                e.cadastro = Some((texto(&p.corpo["backup"]["user"]["username"]), senha));
            } else {
                let existe = e.chave.is_some() && (e.cadastro.is_some() || e.chave == Some("sem_cadastro"));
                let troca = p.corpo["substituir_conta"] == true;
                if troca && p.corpo["chave_perdida"] == true && e.chave == Some("ok") {
                    let texto = "a chave desta conta está funcionando";
                    return (
                        409,
                        json!({ "ok": false, "error": texto, "conta_existente": true, "chave": "ok" }),
                    );
                }
                if existe && !troca {
                    let texto = "este computador já tem uma conta";
                    return (409, json!({ "ok": false, "error": texto, "conta_existente": true }));
                }
                // A versão 0.1.33 troca a chave de quem já estava sem perguntar.
                e.cadastro = Some((usuario, senha));
            }
            e.conta = true;
            e.chave = e.chave.map(|_| "ok");
            (200, json!({ "ok": true, "me": conta(e) }))
        }
        ("GET", "/api/update/status") => (200, atualizacao(e)),
        ("POST", "/api/update/download") => {
            e.andamento = "ready";
            (200, atualizacao(e))
        }
        ("POST", "/api/update/install") => {
            if e.andamento != "ready" {
                return erro(400, "nenhum pacote baixado");
            }
            e.andamento = "done";
            let resposta = atualizacao(e);
            if let Some(tempo) = e.reinicio {
                e.fora_ate = Some(Instant::now() + tempo);
                (e.versao, e.atualizacao, e.andamento) = ("0.1.31", false, "idle");
            }
            (200, resposta)
        }
        ("POST", "/api/dns/enable-system" | "/api/dns/disable-system") => {
            e.dns = caminho.ends_with("enable-system");
            let sistema = json!({ "platform": "linux", "uses_buscalogo_dns": e.dns });
            (
                200,
                json!({ "ok": true, "dns_mode": if e.dns { "system" } else { "local" }, "system": sistema }),
            )
        }
        ("POST", "/api/ca/install-trust") => {
            e.confianca = true;
            let mut resposta =
                json!({ "ok": true, "system_trust_installed": true, "browser_trust_installed": true });
            if !e.aviso_navegadores.is_empty() {
                resposta["browsers_warning"] = json!(e.aviso_navegadores);
            }
            (200, resposta)
        }
        ("POST", "/api/autostart/enable" | "/api/autostart/disable") => {
            e.iniciar_sozinho = caminho.ends_with("enable");
            (200, json!({ "ok": true, "enabled": e.iniciar_sozinho }))
        }
        ("GET", "/api/ca/status") => (
            200,
            json!({
                "leaf_ca_signed": true, "leaf_dns": e.certificado, "leaf_not_after": e.validade,
                "tls_running": e.https, "tls_port": e.porta_https, "role": "client",
                "system_trust_installed": e.confianca, "browser_trust_installed": e.confianca,
                "browser_profiles": if e.confianca { json!(e.navegadores) } else { Value::Null },
            }),
        ),
        ("GET", "/api/sites") => {
            (200, json!({ "sites": if e.sites.is_empty() { Value::Null } else { json!(sites(e)) } }))
        }
        ("GET", "/api/registry") => (200, json!({ "ok": true, "domains": e.dominios })),
        ("GET", _) if caminho.starts_with("/api/dominios/consulta?nome=") => {
            let nome = caminho.rsplit('=').next().unwrap_or_default();
            let situacao = match nome {
                _ if nome.contains('%') => "invalido",
                "banco.bl" => "reservado",
                _ if e.dominios.iter().any(|d| d["domain"] == nome) => "registrado",
                _ => "livre",
            };
            (200, json!({ "dominio": nome, "situacao": situacao }))
        }
        ("POST", "/api/registry/register") if !assinado => erro(401, "faça login"),
        ("POST", "/api/registry/register") => {
            let nome = p.corpo["domain"].as_str().unwrap_or_default();
            if e.dominios.iter().any(|d| d["domain"] == nome) {
                return erro(400, &format!("{nome} já tem dono"));
            }
            let novo = dominio(nome, &[]);
            e.dominios.push(novo.clone());
            (200, json!({ "ok": true, "record": novo }))
        }
        ("POST", _) if caminho.starts_with("/api/registry/") && caminho.ends_with("/update") => {
            if !assinado {
                return erro(401, "faça login");
            }
            let nome = caminho.split('/').nth(3).unwrap_or_default();
            let Some(d) = e.dominios.iter_mut().find(|d| d["domain"] == nome) else {
                return erro(400, "domínio não registrado");
            };
            for campo in ["aaaa", "txt", "ttl"] {
                d[campo] = p.corpo[campo].clone();
            }
            d["nonce"] = json!(d["nonce"].as_u64().unwrap_or(0) + 1);
            (200, json!({ "ok": true, "record": d }))
        }
        ("POST", "/api/sites") => {
            let mut novo = p.corpo.clone();
            let destino = novo["upstream"].as_str().unwrap_or_default().to_owned();
            if e.chave.is_some() {
                let guardado = e.sites.iter().find(|s| s["host"] == novo["host"]);
                let guardado = guardado.and_then(|s| s["upstream"].as_str()).unwrap_or_default();
                if mascara(guardado) == destino {
                    novo["upstream"] = json!(guardado);
                } else if destino.contains(":***@") {
                    return erro(
                        400,
                        "o endereço mudou e a senha dele está escondida (***); escreva a senha de novo",
                    );
                }
            }
            e.sites.retain(|s| s["host"] != novo["host"]);
            e.sites.push(novo);
            (200, json!({ "ok": true }))
        }
        ("DELETE", _) if caminho.starts_with("/api/sites/") => {
            let nome = caminho.rsplit('/').next().unwrap_or_default();
            e.sites.retain(|s| s["host"] != nome);
            (200, json!({ "ok": true }))
        }
        _ => erro(404, "rota desconhecida"),
    }
}
