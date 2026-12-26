//! Abrir e encerrar o Agent, com um programa de mentira no lugar dele.
#![cfg(unix)]

#[path = "apoio/servidor.rs"]
mod servidor;

use std::net::TcpListener;
use std::os::unix::fs::PermissionsExt;
use std::path::{Path, PathBuf};
use std::sync::Arc;
use std::sync::mpsc::channel;
use std::time::{Duration, Instant};

use buscalogo_agent_ui::api::{ApiError, Client};
use buscalogo_agent_ui::config::{Config, Store};
use buscalogo_agent_ui::daemon::{Daemon, Kind, Started};
use buscalogo_agent_ui::desktop::Desktop;
use buscalogo_agent_ui::relaunch::{Relaunch, Resume};
use buscalogo_agent_ui::service::Service;
use buscalogo_agent_ui::ui::{App, Parts, setup};
use egui_kittest::Harness;
use egui_kittest::kittest::Queryable;
use fastframe_shell::Resident;
use servidor::Servidor;

const PORTA: &str = "BL_AGENT_DE_MENTIRA";

/// Não é um teste: é o corpo do programa de mentira, que roda este executável.
#[test]
fn agent_de_mentira() {
    if let Ok(porta) = std::env::var(PORTA) {
        let _s = Servidor::em(&format!("127.0.0.1:{porta}"));
        std::thread::sleep(Duration::from_secs(60));
    }
}

struct Falso {
    pasta: PathBuf,
    porta: u16,
}

impl Falso {
    /// Um `buscalogo-agentd` que recusa a segunda cópia e leva um instante para
    /// encerrar, como o de verdade.
    fn novo(nome: &str, corpo: Option<&str>) -> Self {
        let porta = TcpListener::bind("127.0.0.1:0").unwrap().local_addr().unwrap().port();
        let pasta = std::env::temp_dir().join(format!("bl-{nome}-{}", std::process::id()));
        let _ = std::fs::remove_dir_all(&pasta);
        std::fs::create_dir_all(&pasta).unwrap();
        let eu = std::env::current_exe().unwrap();
        let padrao = format!(
            r#"echo "$@" >> abriu; echo $$ > pid
if ! mkdir trava 2>/dev/null; then echo "o BuscaLogo já está aberto" >&2; exit 1; fi
{PORTA}={porta} "{}" --exact agent_de_mentira & filho=$!
trap 'kill $filho; sleep 0.5; rmdir trava; echo fim >> encerrou; exit 0' TERM
wait"#,
            eu.display()
        );
        let programa = pasta.join("buscalogo-agentd");
        std::fs::write(&programa, format!("#!/bin/sh\n{}\n", corpo.unwrap_or(&padrao))).unwrap();
        std::fs::set_permissions(&programa, std::fs::Permissions::from_mode(0o755)).unwrap();
        Self { pasta, porta }
    }

    fn url(&self) -> String {
        format!("http://127.0.0.1:{}", self.porta)
    }

    fn daemon(&self) -> Daemon {
        Daemon::with(Some(Kind::Program(self.pasta.join("buscalogo-agentd"))))
    }

    /// Alguém de fora encerra o que está aberto.
    fn encerra(&self) {
        let pid = self.le("pid");
        assert!(std::process::Command::new("kill").arg(pid.trim()).status().unwrap().success());
    }

    fn le(&self, arquivo: &str) -> String {
        std::fs::read_to_string(self.pasta.join(arquivo)).unwrap_or_default()
    }
}

impl Drop for Falso {
    fn drop(&mut self) {
        let _ = std::fs::remove_dir_all(&self.pasta);
    }
}

#[test]
fn abre_uma_vez_e_encerra_o_que_abriu() {
    let f = Falso::novo("abre", None);
    let (d, c) = (f.daemon(), Client::new(f.url()));
    assert_eq!(d.start(&c), Ok(Started::Ours));
    assert_eq!(d.start(&c), Ok(Started::Attached), "já atende: não abre outro");
    assert_eq!(f.le("abriu"), "--no-tray\n");
    assert!(d.ours());
    d.stop(&c);
    assert_eq!(f.le("encerrou"), "fim\n", "esperou ele terminar");
    assert!(!d.ours());
    assert_eq!(c.status().unwrap_err(), ApiError::Offline);
}

#[test]
fn nao_encerra_o_que_ja_estava_aberto() {
    let f = Falso::novo("alheio", None);
    let s = Servidor::em(&format!("127.0.0.1:{}", f.porta));
    let (d, c) = (f.daemon(), Client::new(f.url()));
    assert_eq!(d.start(&c), Ok(Started::Attached));
    d.stop(&c);
    assert!(f.le("abriu").is_empty() && s.mudancas().is_empty());
    assert!(c.status().is_ok());
}

#[test]
fn segunda_copia_recusada_vira_ligacao_com_a_primeira() {
    // A primeira ainda está começando: só atende depois que a segunda saiu.
    let f = Falso::novo("segunda", Some("echo 'já está aberto' >&2; exit 1"));
    let porta = f.porta;
    std::thread::spawn(move || {
        std::thread::sleep(Duration::from_millis(1200));
        let _s = Servidor::em(&format!("127.0.0.1:{porta}"));
        std::thread::sleep(Duration::from_secs(20));
    });
    let (d, c) = (f.daemon(), Client::new(f.url()));
    assert_eq!(d.start(&c), Ok(Started::Attached));
    assert!(!d.ours());
}

#[test]
fn agent_que_fecha_em_seguida_ou_nao_existe_tem_explicacao() {
    let f = Falso::novo("fecha", Some("exit 1"));
    let c = Client::new(f.url());
    assert!(f.daemon().start(&c).unwrap_err().contains("abriu e fechou em seguida"));
    let ausente = Daemon::with(Some(Kind::Program("/nao/existe".into())));
    assert!(ausente.start(&c).unwrap_err().contains("Não foi possível abrir"));
    assert!(Daemon::default().start(&c).unwrap_err().contains("não foi encontrado"));
}

#[test]
fn depois_de_atualizar_o_sucessor_continua_nosso() {
    let f = Falso::novo("sucessor", None);
    let (d, c) = (f.daemon(), Client::new(f.url()));
    d.start(&c).unwrap();
    d.will_be_replaced();
    // O script de atualização encerra este e abre outro, que não é filho da janela.
    f.encerra();
    espera(|| c.status() == Err(ApiError::Offline));
    let s = Servidor::em(&format!("127.0.0.1:{}", f.porta));
    assert!(d.ours());
    d.stop(&c);
    assert_eq!(s.mudancas()[0].caminho, "/api/shutdown");
}

#[test]
fn para_a_pedido_quem_quer_que_o_tenha_aberto() {
    let f = Falso::novo("para", None);
    let (d, c) = (f.daemon(), Client::new(f.url()));
    d.start(&c).unwrap();
    assert_eq!(d.halt(&c), Ok(true));
    assert_eq!(f.le("encerrou"), "fim\n");
    let s = Servidor::em(&format!("127.0.0.1:{}", f.porta));
    assert_eq!(d.start(&c), Ok(Started::Attached));
    assert_eq!(d.halt(&c), Ok(true));
    assert_eq!(s.mudancas()[0].caminho, "/api/shutdown");
}

fn espera(pronto: impl Fn() -> bool) {
    let inicio = Instant::now();
    while !pronto() {
        assert!(inicio.elapsed() < Duration::from_secs(10));
        std::thread::sleep(Duration::from_millis(20));
    }
}

#[test]
fn a_janela_nova_herda_o_agent_e_so_troca_por_um_arquivo_mais_novo() {
    let f = Falso::novo("troca", None);
    let s = Servidor::em(&format!("127.0.0.1:{}", f.porta));
    s.estado().conta = false;
    let arquivo = f.pasta.join("janela");
    std::fs::write(&arquivo, "").unwrap();
    let troca = Arc::new(Relaunch::of(&arquivo).unwrap());
    let mut t = com_troca(&f.url(), f.daemon(), Some(troca.clone()));
    t.state_mut().resume(Resume { hidden: false, ours: true });
    aparece(&mut t, "Pronto. O BuscaLogo Agent está na versão 0.1.30.");
    let passa = |t: &mut Harness<'static, App>| {
        for _ in 0..80 {
            std::thread::sleep(Duration::from_millis(10));
            t.step();
        }
    };
    // Outra versão, mas a janela no disco é a mesma.
    s.estado().versao = "0.1.31";
    passa(&mut t);
    assert_eq!(troca.take(), None);
    // Ninguém perde o que está escrevendo.
    t.get_by_label("Minha conta").click();
    aparece(&mut t, "Esqueceu a senha?");
    let campo = (egui::accesskit::Role::TextInput, "Nome de usuário");
    t.get_by_role_and_label(campo.0, campo.1).focus();
    t.step();
    t.get_by_role_and_label(campo.0, campo.1).type_text("ana");
    t.step();
    let depois = std::time::SystemTime::now() + Duration::from_secs(5);
    std::fs::File::options().write(true).open(&arquivo).unwrap().set_modified(depois).unwrap();
    passa(&mut t);
    assert_eq!(troca.take(), None);
    t.get_by_label("Situação").click();
    passa(&mut t);
    t.state_mut().shutdown();
    assert_eq!(troca.take(), Some(Resume { hidden: false, ours: true }));
    assert!(s.mudancas().is_empty(), "o Agent continua");
}

/// O pacote 0.1.31 está instalado, e quem o instalou não reiniciou o Agent.
#[test]
fn a_janela_nova_reinicia_o_agent_de_antes_uma_vez() {
    for (reinicio, minha, pedidos, texto) in [
        (Some(Duration::from_millis(400)), "0.1.31", 1, "atualizado para a versão 0.1.31"),
        (None, "0.1.31", 1, "O Agent continua na versão 0.1.30"),
        (None, "0.1.30", 0, ""),
        // Uma janela mais antiga que o Agent não mexe nele.
        (None, "0.1.9", 0, ""),
    ] {
        let f = Falso::novo("de-antes", None);
        let s = Servidor::em(&format!("127.0.0.1:{}", f.porta));
        s.estado().reinicio = reinicio;
        let mut t = monta(&f.url(), f.daemon(), None, |s| {
            s.version = Some(minha);
            s.patience = Duration::from_secs(2);
        });
        aparece(&mut t, "Ajustes");
        t.get_by_label("Ajustes").click();
        aparece(&mut t, "Atualização");
        aparece(&mut t, texto);
        std::thread::sleep(Duration::from_millis(700));
        t.step();
        assert_eq!(s.mudancas().iter().filter(|m| m.caminho == "/api/system/restart").count(), pedidos);
        assert!(!existe(&f.pasta, "abriu"), "não abre outro enquanto ele reinicia");
    }
}

#[test]
fn a_janela_se_troca_mesmo_sem_o_agent_mudar_de_versao() {
    let f = Falso::novo("por-fora", None);
    let _s = Servidor::em(&format!("127.0.0.1:{}", f.porta));
    let arquivo = f.pasta.join("janela");
    std::fs::write(&arquivo, "").unwrap();
    let troca = Arc::new(Relaunch::of(&arquivo).unwrap());
    let mut t = monta(&f.url(), f.daemon(), Some(troca.clone()), |s| s.settling = Duration::from_millis(900));
    aparece(&mut t, "Tudo funcionando");
    let depois = std::time::SystemTime::now() + Duration::from_secs(5);
    std::fs::File::options().write(true).open(&arquivo).unwrap().set_modified(depois).unwrap();
    t.step();
    assert!(!troca.asked(), "quem instalou ainda pode reiniciar o Agent");
    let inicio = Instant::now();
    while !troca.asked() {
        assert!(inicio.elapsed() < Duration::from_secs(10));
        std::thread::sleep(Duration::from_millis(20));
        t.step();
    }
    assert!(inicio.elapsed() >= Duration::from_millis(800));
}

/// A instalação passou do prazo da janela, e o Agent novo só voltou depois.
#[test]
fn agent_que_volta_depois_do_prazo_continua_nosso() {
    let f = Falso::novo("atrasado", None);
    let s = Servidor::em(&format!("127.0.0.1:{}", f.porta));
    (s.estado().atualizacao, s.estado().andamento) = (true, "ready");
    s.estado().reinicio = Some(Duration::from_secs(4));
    let mut servico = None;
    let mut t = monta(&f.url(), f.daemon(), None, |s| {
        s.patience = Duration::from_secs(1);
        servico = Some(s.clone());
    });
    t.state_mut().resume(Resume { hidden: false, ours: true });
    for botao in ["Instalar atualização", "Instalar agora"] {
        aparece(&mut t, botao);
        t.get_by_label(botao).click();
        t.step();
    }
    aparece(&mut t, "O Agent não está em execução");
    aparece(&mut t, "O BuscaLogo Agent foi atualizado para a versão 0.1.31.");
    assert!(t.query_all_by_label_contains("ainda não voltou").next().is_none());
    // "Sair" volta a parar o Agent.
    servico.unwrap().stop_daemon();
    assert_eq!(s.mudancas().last().unwrap().caminho, "/api/shutdown");
}

/// Quem não era nosso não passa a ser, e uma tentativa que falhou não muda nada.
#[test]
fn sucessor_atrasado_so_e_nosso_se_o_anterior_era() {
    let d = Daemon::with(None);
    d.will_be_replaced();
    d.not_replaced("0.1.30");
    assert!(!d.seen("0.1.31") && !d.ours());
    d.adopt();
    d.not_replaced("0.1.30");
    assert!(!d.seen("0.1.30") && !d.ours());
    assert!(d.seen("0.1.31") && d.ours());
    assert!(!d.seen("0.1.31"), "só avisa uma vez");
}

fn tela(url: &str, daemon: Daemon) -> Harness<'static, App> {
    com_troca(url, daemon, None)
}

fn com_troca(url: &str, daemon: Daemon, relaunch: Option<Arc<Relaunch>>) -> Harness<'static, App> {
    monta(url, daemon, relaunch, |_| {})
}

fn monta(
    url: &str,
    daemon: Daemon,
    relaunch: Option<Arc<Relaunch>>,
    ajusta: impl FnOnce(&mut Service),
) -> Harness<'static, App> {
    let (tx, events) = channel();
    let mut service = Service::new(Client::new(url.to_owned()), tx, || {});
    service.daemon = Arc::new(daemon);
    ajusta(&mut service);
    let parts = Parts {
        store: Store::at(None),
        config: Config::default(),
        service,
        events,
        desktop: Desktop::default(),
        session: Default::default(),
        relaunch,
    };
    let mut pronto = false;
    let desenha = move |ui: &mut egui::Ui, app: &mut App| {
        if !std::mem::replace(&mut pronto, true) {
            setup(ui.ctx(), Default::default());
        }
        app.background(Duration::from_millis(300));
        app.draw(ui);
    };
    Harness::builder().with_size(egui::vec2(1000.0, 900.0)).build_ui_state(desenha, App::new(parts))
}

fn aparece(t: &mut Harness<'static, App>, texto: &str) {
    let inicio = Instant::now();
    while t.query_all_by_label_contains(texto).next().is_none() {
        assert!(inicio.elapsed() < Duration::from_secs(15), "não apareceu: {texto}\n{:?}", t.root());
        std::thread::sleep(Duration::from_millis(10));
        t.step();
    }
}

fn existe(pasta: &Path, arquivo: &str) -> bool {
    pasta.join(arquivo).exists()
}

#[test]
fn a_janela_abre_o_agent_sozinha_so_na_primeira_vez() {
    let f = Falso::novo("janela", None);
    let mut t = tela(&f.url(), f.daemon());
    aparece(&mut t, "Abrindo o BuscaLogo Agent…");
    aparece(&mut t, "Tudo funcionando");
    // Alguém o parou: a janela oferece, sem insistir.
    f.encerra();
    aparece(&mut t, "O Agent não está em execução");
    std::thread::sleep(Duration::from_millis(800));
    t.step();
    assert_eq!(f.le("abriu").lines().count(), 1);
    t.get_by_label("Abrir o Agent").click();
    t.step();
    aparece(&mut t, "Tudo funcionando");
    // Fechar a janela não é sair: o Agent fica.
    t.state_mut().shutdown();
    assert!(existe(&f.pasta, "trava"));
    f.encerra();
}

#[test]
fn a_janela_explica_quando_nao_consegue() {
    let f = Falso::novo("explica", Some("exit 1"));
    let mut t = tela(&f.url(), f.daemon());
    aparece(&mut t, "abriu e fechou em seguida");
    aparece(&mut t, "Abrir o Agent");
}
