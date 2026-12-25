//! O cliente da API contra um Agent simulado.

#[path = "apoio/servidor.rs"]
mod servidor;

use std::net::TcpListener;
use std::sync::mpsc::{Receiver, channel};
use std::time::Duration;

use buscalogo_agent_ui::api::models::Availability;
use buscalogo_agent_ui::api::{ApiError, Client};
use buscalogo_agent_ui::domains::Choice;
use buscalogo_agent_ui::service::{Event, Service};
use serde_json::json;
use servidor::{ENDERECO, SESSAO, Servidor, dominio};

fn cliente(s: &Servidor) -> Client {
    Client::new(s.url.clone())
}

fn servico(url: &str) -> (Service, Receiver<Event>) {
    let (tx, rx) = channel();
    (Service::new(Client::new(url.to_owned()), tx, || {}), rx)
}

fn espera(rx: &Receiver<Event>) -> Event {
    rx.recv_timeout(Duration::from_secs(10)).expect("sem resposta do serviço")
}

/// Endereço em que ninguém atende.
fn desligado() -> String {
    let porta = TcpListener::bind("127.0.0.1:0").unwrap().local_addr().unwrap().port();
    format!("http://127.0.0.1:{porta}")
}

#[test]
fn le_o_estado_do_agent() {
    let s = Servidor::novo();
    s.estado().atualizacao = true;
    let c = cliente(&s);
    let status = c.status().unwrap();
    assert_eq!(status.version, "0.1.30");
    assert!(status.services.coredns.running() && status.system.uses_buscalogo_dns);
    let malha = c.mesh().unwrap();
    // O vizinho com zero segundos ainda não conectou.
    assert_eq!((malha.own.address.as_str(), malha.connected()), (ENDERECO, 6));
    assert_eq!(c.account().unwrap().user.username, "ana");
    let nova = c.update().unwrap();
    assert!(nova.available && nova.latest == "0.1.31");
    assert!(c.sites().unwrap().is_empty());
}

#[test]
fn agent_desligado_e_um_estado_proprio() {
    let url = desligado();
    let c = Client::new(url.clone());
    assert_eq!(c.status().unwrap_err(), ApiError::Offline);
    assert_eq!(c.register("loja.bl").unwrap_err(), ApiError::Offline);
    let (servico, rx) = servico(&url);
    servico.overview();
    assert!(matches!(espera(&rx), Event::Overview(Err(ApiError::Offline))));
}

#[test]
fn erros_viram_frases_simples() {
    let s = Servidor::novo();
    let c = cliente(&s);
    let falha = |rota, codigo, texto: &str| s.estado().falhas = vec![(rota, codigo, texto.to_owned())];

    falha("/api/registry", 500, r#"{"error":"open /var/x: dial tcp"}"#);
    let e = c.domains().unwrap_err().to_string();
    assert_eq!(e, "O Agent não conseguiu concluir o pedido. Tente de novo.");
    // Nem todo erro vem em JSON.
    falha("/api/status", 403, "Forbidden\n");
    assert!(matches!(c.status().unwrap_err(), ApiError::Refused(_)));
    falha("/api/status", 200, "<html>outro programa</html>");
    assert_eq!(c.status().unwrap_err(), ApiError::Unexpected);
    falha("/api/status", 200, "{}");
    assert_eq!(c.status().unwrap_err(), ApiError::Unexpected);
    falha("/api/dominios", 503, r#"{"error":"o registro de domínios ainda não foi aberto"}"#);
    assert_eq!(c.lookup("a.bl").unwrap_err().to_string(), "O registro de domínios ainda não foi aberto.");
}

#[test]
fn uma_parte_que_falha_nao_esconde_o_inicio() {
    let s = Servidor::novo();
    s.estado().falhas = vec![("/api/update", 503, "{}".into()), ("/api/yggdrasil", 500, String::new())];
    let (servico, rx) = servico(&s.url);
    servico.overview();
    let Event::Overview(Ok(o)) = espera(&rx) else { panic!() };
    assert!(o.update.is_none() && o.mesh.is_none() && o.account.is_some());
}

#[test]
fn consulta_e_registra_um_nome() {
    let s = Servidor::novo();
    let c = cliente(&s);
    assert_eq!(c.lookup("padaria.bl"), Ok(Availability::Livre));
    assert_eq!(c.lookup("ocupado.bl"), Ok(Availability::Registrado));
    assert_eq!(c.lookup("banco.bl"), Ok(Availability::Reservado));
    assert_eq!(c.lookup("ação.bl"), Ok(Availability::Invalido));
    c.register("padaria.bl").unwrap();
    let enviado = s.mudancas();
    assert_eq!(enviado.len(), 1);
    assert_eq!(enviado[0].corpo, json!({ "domain": "padaria.bl" }));
    assert_eq!(enviado[0].cookie, format!("bl_account_session={SESSAO}"));
    assert_eq!(c.register("ocupado.bl").unwrap_err().to_string(), "ocupado.bl já tem dono.");
}

#[test]
fn registro_devolvido_com_outro_dono_nao_vale() {
    let s = Servidor::novo();
    let resposta = json!({ "ok": true, "record": { "domain": "x.bl", "owner": "TWFv" } }).to_string();
    s.estado().falhas = vec![("/api/registry/register", 200, resposta)];
    assert_eq!(cliente(&s).register("x.bl").unwrap_err().to_string(), "x.bl já tem dono.");
}

#[test]
fn sem_conta_aberta_nada_e_enviado() {
    let s = Servidor::novo();
    s.estado().conta = false;
    assert_eq!(cliente(&s).register("padaria.bl").unwrap_err(), ApiError::LoginRequired);
    assert!(s.mudancas().is_empty());
}

#[test]
fn salva_programa_e_dns_na_ordem() {
    let s = Servidor::novo();
    s.estado().dominios.push(dominio("loja.bl", &["v=outro"]));
    let (servico, rx) = servico(&s.url);
    servico.portfolio();
    let Event::Portfolio(Ok(p)) = espera(&rx) else { panic!() };
    let d = p.domain("loja.bl").unwrap();
    let escolha = Choice::Program(p.parse_target("3000").unwrap());
    let passos = p.plan(d, "app.loja.bl", &escolha).unwrap();
    servico.save(passos.clone(), "Pronto.".into());
    assert!(matches!(espera(&rx), Event::Saved(Ok(t)) if t == "Pronto."));
    let enviado = s.mudancas();
    assert_eq!(enviado[0].caminho, "/api/sites");
    assert_eq!(
        enviado[0].corpo,
        json!({ "host": "app.loja.bl", "type": "proxy", "upstream": "http://127.0.0.1:3000", "enabled": true })
    );
    assert_eq!(enviado[1].caminho, "/api/registry/loja.bl/update");
    assert_eq!(enviado[1].corpo["txt"], json!(["v=outro", format!("bl1 app AAAA {ENDERECO}")]));
    assert_eq!(enviado[1].corpo["aaaa"], json!([ENDERECO]));

    // A mesma mudança de novo parte de uma versão antiga: nada é enviado.
    servico.save(passos, String::new());
    let Event::Saved(Err(e)) = espera(&rx) else { panic!() };
    assert_eq!(e, "Este domínio mudou em outro lugar. Confira e salve de novo.");
    assert_eq!(s.mudancas().len(), 2);
}

#[test]
fn falha_no_meio_avisa_que_parte_foi_salva() {
    let s = Servidor::novo();
    s.estado().dominios.push(dominio("loja.bl", &[]));
    s.estado().falhas = vec![("/api/registry/loja.bl/update", 500, "{}".into())];
    let (servico, rx) = servico(&s.url);
    servico.portfolio();
    let Event::Portfolio(Ok(p)) = espera(&rx) else { panic!() };
    let escolha = Choice::Program(p.parse_target("3000").unwrap());
    servico.save(p.plan(&p.domains[0], "app.loja.bl", &escolha).unwrap(), String::new());
    let Event::Saved(Err(e)) = espera(&rx) else { panic!() };
    assert!(e.starts_with("Só parte da mudança foi salva."), "{e}");
}

#[test]
fn confere_se_o_programa_responde() {
    let programa = TcpListener::bind("127.0.0.1:0").unwrap();
    let vivo = format!("http://{}", programa.local_addr().unwrap());
    let morto = desligado();
    let (servico, rx) = servico("http://127.0.0.1:1");
    servico.probe(vec![vivo.clone(), morto.clone()]);
    let Event::Probed(r) = espera(&rx) else { panic!() };
    assert_eq!((r[&vivo], r[&morto]), (true, false));
    let porta = programa.local_addr().unwrap().port();
    servico.scan(vec![porta]);
    assert!(matches!(espera(&rx), Event::Scanned(p) if p == [porta]));
}
