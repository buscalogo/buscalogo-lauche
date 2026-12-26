//! Chamadas ao Agent, sempre em threads de trabalho.
//!
//! A interface pede e segue em frente; as respostas chegam como [`Event`].

use std::collections::HashMap;
use std::path::PathBuf;
use std::sync::Arc;
use std::sync::atomic::{AtomicUsize, Ordering};
use std::sync::mpsc::Sender;
use std::time::{Duration, Instant};

use crate::api::models::{Account, Availability, Certificate, KeyState, Mesh, SelfUpdate, Status, Update};
use crate::api::{ApiError, Client, Repair};
use crate::autostart::Folders;
use crate::daemon::{Daemon, Started};
use crate::domains::{Portfolio, Sources, Step, answers};
use crate::secret::{Backup, Password, Saved};

/// Quanto esperar um programa responder.
const PROBE: Duration = Duration::from_secs(4);
/// Conferências ao mesmo tempo.
const PROBES: usize = 8;

/// O reinício leva uns quinze segundos; computadores lentos, bem mais.
const PATIENCE: Duration = Duration::from_secs(150);

/// O que a tela "Início" mostra.
#[derive(Clone, Debug, Default, PartialEq)]
pub struct Overview {
    pub status: Status,
    /// `None` quando o Agent não soube dizer.
    pub mesh: Option<Mesh>,
    pub account: Option<Account>,
    /// O Agent não consegue consultar a conta há mais tempo que o de uma partida
    /// normal.
    pub account_stuck: bool,
    /// Só no Agent completo.
    pub update: Option<Update>,
    /// Só no BuscaLogo DNS, quando ele informa.
    pub self_update: Option<SelfUpdate>,
}

impl Overview {
    /// Quem responde é o BuscaLogo DNS, e não o Agent.
    pub fn light(&self) -> bool {
        self.status.light() || self.account.as_ref().is_some_and(|a| a.account_disabled)
    }
}

#[derive(Debug)]
pub enum Event {
    /// Outra execução do app pediu a janela.
    ShowWindow,
    Overview(Result<Box<Overview>, ApiError>),
    Portfolio(Result<Box<Portfolio>, ApiError>),
    Certificate(Result<Certificate, ApiError>),
    /// A situação de um nome procurado.
    Looked {
        name: String,
        result: Result<Availability, ApiError>,
    },
    Registered {
        name: String,
        result: Result<(), ApiError>,
    },
    /// O Agent foi aberto, ou por que não foi.
    Started(Result<Started, String>),
    /// Fim de um ajuste deste computador.
    Set {
        setting: Setting,
        result: Result<Outcome, ApiError>,
    },
    /// Andamento da atualização do Agent.
    Update(UpdateStep),
    /// A conta depois de criar, entrar, sair ou recuperar.
    Account {
        change: AccountChange,
        result: Result<Account, ApiError>,
    },
    /// O arquivo escolhido, já conferido; `None` se a pessoa desistiu.
    BackupChosen(Option<Result<Backup, &'static str>>),
    /// Fim do reparo do banco de dados.
    Repaired(Result<Repair, ApiError>),
    /// Onde a cópia de segurança foi salva; `None` se a pessoa desistiu.
    BackupSaved(Option<Result<Saved, String>>),
    /// Fim de uma mudança; o texto já está pronto para a tela.
    Saved(Result<String, String>),
    /// Quais destinos responderam.
    Probed(HashMap<String, bool>),
    /// Portas comuns em que há um programa.
    Scanned(Vec<u16>),
}

/// Um ajuste deste computador.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum Setting {
    /// Usar o DNS do BuscaLogo.
    Dns(bool),
    /// Instalar o certificado do BuscaLogo.
    Trust,
    /// Iniciar o Agent com o computador.
    Autostart(bool),
    /// Parar o Agent, seja quem for que o abriu.
    Stop,
}

/// O Agent aceitou o ajuste.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum Outcome {
    Done,
    /// Aceitou, mas a situação não é a pedida.
    Partial,
    /// Certificado: o computador aceitou, mas não todos os navegadores.
    SystemOnly,
}

#[derive(Clone, Debug, PartialEq, Eq)]
pub enum UpdateStep {
    /// Porcentagem.
    Downloading(u8),
    Installing,
    Restarting,
    /// O texto já está pronto para a tela.
    Finished(Result<String, String>),
}

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum AccountChange {
    Created,
    SignedIn,
    SignedOut,
    Restored,
}

pub type ChoosePlace = Arc<dyn Fn(&str) -> Option<PathBuf> + Send + Sync>;

#[derive(Clone)]
pub struct Service {
    client: Arc<Client>,
    tx: Sender<Event>,
    wake: Arc<dyn Fn() + Send + Sync>,
    /// Quanto esperar o Agent voltar depois de uma atualização.
    pub patience: Duration,
    pub daemon: Arc<Daemon>,
    /// Quanto a consulta da conta pode demorar em uma partida normal.
    pub account_patience: Duration,
    /// De onde saber se o Agent abre sozinho. `None`: vale o que ele diz.
    pub autostart: Option<Folders>,
    /// Pergunta onde salvar um arquivo com este nome.
    pub choose_place: ChoosePlace,
    /// Pedidos em andamento.
    running: Arc<AtomicUsize>,
}

impl Service {
    /// `wake` é chamado depois de cada evento.
    pub fn new(client: Client, tx: Sender<Event>, wake: impl Fn() + Send + Sync + 'static) -> Self {
        Self {
            client: Arc::new(client),
            tx,
            wake: Arc::new(wake),
            patience: PATIENCE,
            daemon: Arc::default(),
            account_patience: Duration::from_secs(60),
            autostart: None,
            choose_place: Arc::new(choose_place),
            running: Arc::default(),
        }
    }

    /// Endereço do Agent, que também serve o painel completo.
    pub fn panel_url(&self) -> &str {
        self.client.base()
    }

    fn background(&self, name: &str, work: impl FnOnce(&Client) -> Event + Send + 'static) {
        let Self { client, tx, wake, running, .. } = self.clone();
        running.fetch_add(1, Ordering::Relaxed);
        let done = running.clone();
        let run = move || {
            let _ = tx.send(work(&client));
            done.fetch_sub(1, Ordering::Relaxed);
            wake();
        };
        // Só falha sem memória ou no limite de threads do sistema.
        if let Err(e) = std::thread::Builder::new().name(name.into()).spawn(run) {
            running.fetch_sub(1, Ordering::Relaxed);
            eprintln!("não foi possível criar a thread {name}: {e}");
        }
    }

    /// Nenhum pedido em andamento?
    pub fn idle(&self) -> bool {
        self.running.load(Ordering::Relaxed) == 0
    }

    pub fn overview(&self) {
        let folders = self.autostart.clone();
        self.background("inicio", move |c| {
            let mut result = overview(c);
            if let (Ok(o), Some(folders)) = (&mut result, folders) {
                o.status.autostart = folders.on();
            }
            Event::Overview(result.map(Box::new))
        });
    }

    pub fn portfolio(&self) {
        self.background("dominios", |c| Event::Portfolio(portfolio(c).map(Box::new)));
    }

    pub fn certificate(&self) {
        self.background("certificado", |c| Event::Certificate(c.certificate()));
    }

    /// Abre o Agent, que não está em execução.
    pub fn start_daemon(&self) {
        let daemon = self.daemon.clone();
        self.background("abrir", move |c| Event::Started(daemon.start(c)));
    }

    /// Ao sair: encerra o Agent que esta janela abriu.
    pub fn stop_daemon(&self) {
        self.daemon.stop(&self.client);
    }

    pub fn set(&self, setting: Setting) {
        let (folders, daemon) = (self.autostart.clone(), self.daemon.clone());
        self.background("ajuste", move |c| {
            let outcome = |done| if done { Outcome::Done } else { Outcome::Partial };
            let result = match setting {
                Setting::Dns(on) => c.set_dns(on).map(outcome),
                Setting::Trust => c.install_trust().map(|(system, browsers)| match (system, browsers) {
                    (true, true) => Outcome::Done,
                    (true, false) => Outcome::SystemOnly,
                    _ => Outcome::Partial,
                }),
                Setting::Autostart(on) => {
                    c.set_autostart(on).map(|said| outcome(folders.map_or(said, |f| f.on() == on)))
                }
                Setting::Stop => daemon.halt(c).map(outcome),
            };
            Event::Set { setting, result }
        });
    }

    /// Baixa e instala a versão nova, e espera o Agent voltar. `current` é a
    /// versão que está rodando.
    pub fn install_update(&self, current: String) {
        let Self { tx, wake, patience, daemon, .. } = self.clone();
        self.background("atualizacao", move |c| {
            let tell = |step| {
                if step == UpdateStep::Installing {
                    daemon.will_be_replaced(true);
                }
                let _ = tx.send(Event::Update(step));
                wake();
            };
            let result = install_update(c, &current, patience, tell);
            if result.is_err() {
                daemon.will_be_replaced(false);
            }
            Event::Update(UpdateStep::Finished(result))
        });
    }

    pub fn lookup(&self, name: String) {
        self.background("busca", move |c| Event::Looked { result: c.lookup(&name), name });
    }

    pub fn register(&self, name: String) {
        self.background("registro", move |c| Event::Registered { result: c.register(&name), name });
    }

    fn account(
        &self,
        change: AccountChange,
        work: impl FnOnce(&Client) -> Result<Account, ApiError> + Send + 'static,
    ) {
        self.background("conta", move |c| Event::Account { change, result: work(c) });
    }

    pub fn create_account(&self, username: String, password: Password) {
        self.account(AccountChange::Created, move |c| c.create_account(&username, &password));
    }

    pub fn replace_account(&self, username: String, password: Password, seen: KeyState) {
        self.account(AccountChange::Created, move |c| c.replace_account(&username, &password, seen));
    }

    pub fn sign_in(&self, username: String, password: Password) {
        self.account(AccountChange::SignedIn, move |c| c.sign_in(&username, &password));
    }

    pub fn sign_out(&self) {
        self.account(AccountChange::SignedOut, Client::sign_out);
    }

    pub fn repair_database(&self) {
        self.background("reparo", |c| Event::Repaired(c.repair_database()));
    }

    pub fn restore(&self, backup: Backup, password: Password, replace: bool) {
        self.account(AccountChange::Restored, move |c| c.restore(&backup, &password, replace));
    }

    /// Abre a janela do sistema para escolher a cópia de segurança.
    pub fn choose_backup(&self) {
        self.background("arquivo", |_| {
            // Onde o navegador costuma salvar a cópia.
            let downloads = start_folder().map(|home| home.join("Downloads"));
            let dialog = rfd::FileDialog::new()
                .set_directory(downloads.filter(|d| d.is_dir()).unwrap_or_default())
                .set_title("Escolha a cópia de segurança")
                .add_filter("Cópia de segurança", &["json"]);
            Event::BackupChosen(dialog.pick_file().map(|path| Backup::read(&path)))
        });
    }

    /// Pergunta onde salvar e grava ali a cópia de segurança. A chave só é
    /// pedida ao Agent depois da escolha.
    pub fn save_backup(&self, username: &str) {
        let (choose, username) = (self.choose_place.clone(), username.to_owned());
        self.background("copia", move |c| {
            let safe = |ch: char| ch.is_ascii_alphanumeric() || "-_.".contains(ch);
            let name: String = username.chars().filter(|ch| safe(*ch)).collect();
            let place = choose(&format!("buscalogo-backup-{name}.json"));
            Event::BackupSaved(place.map(|path| {
                let backup = c.export_backup().map_err(|e| e.to_string())?;
                if backup.username() != username {
                    return Err("A conta mudou enquanto você escolhia o lugar. Nada foi salvo.".into());
                }
                backup.save(&path).map_err(str::to_owned)
            }))
        });
    }

    pub fn read_backup(&self, path: PathBuf) {
        self.background("arquivo", move |_| Event::BackupChosen(Some(Backup::read(&path))));
    }

    /// Executa as mudanças em ordem e para na primeira que falhar.
    pub fn save(&self, steps: Vec<Step>, done: String) {
        self.background("mudanca", move |c| Event::Saved(save(c, &steps).map(|()| done)));
    }

    /// Confere quais destinos têm um programa respondendo.
    ///
    /// Esta conexão sai da própria janela, e não do Agent: abre uma conexão TCP
    /// com cada programa e a fecha sem enviar nada. O Agent só faz essa
    /// conferência para o site registro.bl (`/api/site/proxy/testar`, que exige
    /// a origem dele), e o painel HTML não a faz. Sem ela, um programa fechado
    /// apareceria "No ar".
    pub fn probe(&self, targets: Vec<String>) {
        self.background("programas", move |_| Event::Probed(probe(&targets)));
    }

    pub fn scan(&self, ports: Vec<u16>) {
        self.background("portas", move |_| {
            let targets: Vec<String> = ports.iter().map(|p| format!("http://127.0.0.1:{p}")).collect();
            let up = probe(&targets);
            let found = ports.iter().zip(&targets).filter(|(_, t)| up.get(*t) == Some(&true));
            Event::Scanned(found.map(|(p, _)| *p).collect())
        });
    }
}

/// Pasta da pessoa. No Windows, a janela do sistema já abre em Documentos ou na
/// última pasta usada, onde a cópia foi salva.
fn start_folder() -> Option<PathBuf> {
    if cfg!(windows) { None } else { std::env::home_dir() }
}

fn choose_place(name: &str) -> Option<PathBuf> {
    rfd::FileDialog::new()
        .set_directory(start_folder().unwrap_or_default())
        .set_file_name(name)
        .set_title("Salvar a cópia de segurança")
        .add_filter("Cópia de segurança", &["json"])
        .save_file()
}

fn overview(c: &Client) -> Result<Overview, ApiError> {
    // O estado geral é indispensável; o resto pode faltar sem esconder a tela.
    let status = c.status()?;
    let account = c.account();
    let light = status.light();
    Ok(Overview {
        status,
        mesh: c.mesh().ok(),
        // Quem conta o tempo é a interface.
        account_stuck: account == Err(ApiError::AccountUnread),
        account: account.ok(),
        update: if light { None } else { c.update().ok() },
        self_update: if light { c.self_update().ok() } else { None },
    })
}

fn install_update(
    c: &Client,
    current: &str,
    patience: Duration,
    tell: impl Fn(UpdateStep),
) -> Result<String, String> {
    const PAUSE: Duration = Duration::from_millis(500);
    let text = |e: ApiError| e.to_string();
    if c.update().map_err(text)?.state != "ready" {
        tell(UpdateStep::Downloading(0));
        // A resposta só vem no fim; o andamento vem de outra consulta.
        std::thread::scope(|s| {
            let download = s.spawn(|| c.download_update());
            while !download.is_finished() {
                std::thread::sleep(PAUSE.min(patience / 10));
                if let Some(u) = c.update().ok().filter(|u| u.state == "downloading") {
                    tell(UpdateStep::Downloading(u.progress.min(100)));
                }
            }
            download.join().unwrap_or(Err(ApiError::Unexpected))
        })
        .map_err(|e| match e {
            ApiError::Offline | ApiError::Timeout => {
                "O download foi interrompido. Nada foi instalado; tente de novo.".to_owned()
            }
            e => e.to_string(),
        })?;
    }
    tell(UpdateStep::Installing);
    match c.install_update() {
        // O Agent pode reiniciar antes de responder: quem diz se deu certo é a
        // versão que voltar.
        Ok(_) | Err(ApiError::Offline | ApiError::Timeout | ApiError::Unexpected) => {}
        Err(e) => return Err(e.to_string()),
    }
    tell(UpdateStep::Restarting);
    let started = Instant::now();
    let mut answered = false;
    while started.elapsed() < patience {
        std::thread::sleep(PAUSE.min(patience / 10));
        let version = c.status().map(|s| s.version);
        answered = version.is_ok();
        if let Some(version) = version.ok().filter(|v| v != current) {
            return Ok(format!("Pronto. O BuscaLogo Agent foi atualizado para a versão {version}."));
        }
    }
    Err(if answered {
        format!("O Agent continua na versão {current}. Tente de novo ou reinicie o computador.")
    } else {
        "O Agent ainda não voltou. Espere mais um pouco; se ele não voltar, reinicie o computador.".to_owned()
    })
}

fn portfolio(c: &Client) -> Result<Portfolio, ApiError> {
    let status = c.status()?;
    let account = c.account()?;
    if !account.logged_in {
        return Ok(Portfolio::default());
    }
    Ok(Portfolio::new(Sources {
        records: c.domains()?,
        sites: c.sites()?,
        // Sem estes dois a lista continua útil.
        certificate: c.certificate().unwrap_or_default(),
        https: status.https(),
        address: c.mesh().map(|m| m.own.address).unwrap_or_default(),
        settings: status.config,
        account,
    }))
}

fn save(c: &Client, steps: &[Step]) -> Result<(), String> {
    // A versão é conferida antes de tudo, para não salvar pela metade.
    for step in steps {
        if let Step::SaveDns(record) = step {
            c.check_version(record).map_err(|e| e.to_string())?;
        }
    }
    for (i, step) in steps.iter().enumerate() {
        let result = match step {
            Step::SaveSite { host, target, enabled } => c.save_proxy(host, target, *enabled),
            Step::RemoveSite { host } => c.remove_site(host),
            Step::SaveDns(record) => c.save_dns(record),
        };
        result.map_err(|e| {
            if i == 0 { e.to_string() } else { format!("Só parte da mudança foi salva. {e}") }
        })?;
    }
    Ok(())
}

fn probe(targets: &[String]) -> HashMap<String, bool> {
    let mut out = HashMap::new();
    for group in targets.chunks(PROBES) {
        std::thread::scope(|s| {
            let running: Vec<_> = group.iter().map(|t| (t, s.spawn(|| answers(t, PROBE)))).collect();
            for (target, thread) in running {
                out.insert(target.clone(), thread.join().unwrap_or(false));
            }
        });
    }
    out
}
