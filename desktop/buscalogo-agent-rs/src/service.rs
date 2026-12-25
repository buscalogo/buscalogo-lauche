//! Chamadas ao Agent, sempre em threads de trabalho.
//!
//! A interface pede e segue em frente; as respostas chegam como [`Event`].

use std::collections::HashMap;
use std::sync::Arc;
use std::sync::mpsc::Sender;
use std::time::Duration;

use crate::api::models::{Account, Availability, Mesh, Status, Update};
use crate::api::{ApiError, Client};
use crate::domains::{Portfolio, Sources, Step, answers};

/// Quanto esperar um programa responder.
const PROBE: Duration = Duration::from_secs(4);
/// Conferências ao mesmo tempo.
const PROBES: usize = 8;

/// O que a tela "Início" mostra.
#[derive(Clone, Debug, Default, PartialEq)]
pub struct Overview {
    pub status: Status,
    /// `None` quando o Agent não soube dizer.
    pub mesh: Option<Mesh>,
    pub account: Option<Account>,
    pub update: Option<Update>,
}

#[derive(Debug)]
pub enum Event {
    /// Outra execução do app pediu a janela.
    ShowWindow,
    Overview(Result<Box<Overview>, ApiError>),
    Portfolio(Result<Box<Portfolio>, ApiError>),
    /// A situação de um nome procurado.
    Looked {
        name: String,
        result: Result<Availability, ApiError>,
    },
    Registered {
        name: String,
        result: Result<(), ApiError>,
    },
    /// Fim de uma mudança; o texto já está pronto para a tela.
    Saved(Result<String, String>),
    /// Quais destinos responderam.
    Probed(HashMap<String, bool>),
    /// Portas comuns em que há um programa.
    Scanned(Vec<u16>),
}

#[derive(Clone)]
pub struct Service {
    client: Arc<Client>,
    tx: Sender<Event>,
    wake: Arc<dyn Fn() + Send + Sync>,
}

impl Service {
    /// `wake` é chamado depois de cada evento.
    pub fn new(client: Client, tx: Sender<Event>, wake: impl Fn() + Send + Sync + 'static) -> Self {
        Self { client: Arc::new(client), tx, wake: Arc::new(wake) }
    }

    /// Endereço do Agent, que também serve o painel completo.
    pub fn panel_url(&self) -> &str {
        self.client.base()
    }

    fn background(&self, name: &str, work: impl FnOnce(&Client) -> Event + Send + 'static) {
        let Self { client, tx, wake } = self.clone();
        let run = move || {
            let _ = tx.send(work(&client));
            wake();
        };
        // Só falha sem memória ou no limite de threads do sistema.
        if let Err(e) = std::thread::Builder::new().name(name.into()).spawn(run) {
            eprintln!("não foi possível criar a thread {name}: {e}");
        }
    }

    pub fn overview(&self) {
        self.background("inicio", |c| Event::Overview(overview(c).map(Box::new)));
    }

    pub fn portfolio(&self) {
        self.background("dominios", |c| Event::Portfolio(portfolio(c).map(Box::new)));
    }

    pub fn lookup(&self, name: String) {
        self.background("busca", move |c| Event::Looked { result: c.lookup(&name), name });
    }

    pub fn register(&self, name: String) {
        self.background("registro", move |c| Event::Registered { result: c.register(&name), name });
    }

    /// Executa as mudanças em ordem e para na primeira que falhar.
    pub fn save(&self, steps: Vec<Step>, done: String) {
        self.background("mudanca", move |c| Event::Saved(save(c, &steps).map(|()| done)));
    }

    /// Confere quais destinos têm um programa respondendo.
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

fn overview(c: &Client) -> Result<Overview, ApiError> {
    // O estado geral é indispensável; o resto pode faltar sem esconder a tela.
    let status = c.status()?;
    Ok(Overview { status, mesh: c.mesh().ok(), account: c.account().ok(), update: c.update().ok() })
}

fn portfolio(c: &Client) -> Result<Portfolio, ApiError> {
    let status = c.status()?;
    let account = c.account()?;
    if account.account_disabled || !account.logged_in {
        return Ok(Portfolio {
            light_client: account.account_disabled,
            signed_in: account.logged_in,
            ..Portfolio::default()
        });
    }
    Ok(Portfolio::new(Sources {
        records: c.domains()?,
        sites: c.sites()?,
        // Sem estes dois a lista continua útil.
        certificate: c.certificate().unwrap_or_default(),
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
