//! O cliente da API contra um Agent simulado.

#[path = "apoio/servidor.rs"]
mod servidor;

use std::net::TcpListener;
use std::sync::mpsc::{Receiver, channel};
use std::time::Duration;

use buscalogo_agent_ui::api::models::{Availability, KeyState};
use buscalogo_agent_ui::api::{ApiError, Client};
use buscalogo_agent_ui::domains::Choice;
use buscalogo_agent_ui::secret::{Backup, Saved};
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

/// O `/api/status` do Agent traz a senha do banco interno.
#[test]
fn a_senha_interna_do_agent_e_descartada() {
    let s = Servidor::novo();
    let c = cliente(&s);
    // A resposta simulada traz mesmo a senha.
    let bruto = {
        use std::io::{Read, Write};
        let mut t = std::net::TcpStream::connect(s.url.trim_start_matches("http://")).unwrap();
        t.write_all(b"GET /api/status HTTP/1.1\r\nHost: x\r\n\r\n").unwrap();
        let mut texto = String::new();
        t.read_to_string(&mut texto).unwrap();
        texto
    };
    assert!(bruto.contains("nao-deve-ser-lida"));
    assert!(!format!("{:?}", c.status().unwrap()).contains("nao-deve-ser-lida"));

    let (servico, rx) = servico(&s.url);
    servico.overview();
    assert!(!format!("{:?}", espera(&rx)).contains("nao-deve-ser-lida"));
    servico.portfolio();
    assert!(!format!("{:?}", espera(&rx)).contains("nao-deve-ser-lida"));

    // Nem em um erro de leitura, com o campo fora do formato esperado.
    let torto = r#"{"version":"1","config":{"couchdb":"nao-deve-ser-lida"}}"#;
    s.estado().falhas.push(("/api/status", 200, torto.into()));
    let erro = c.status().unwrap_err();
    assert_eq!(erro, ApiError::Unexpected);
    assert!(!format!("{erro:?} {erro}").contains("nao-deve-ser-lida"));
}

#[test]
fn sem_o_banco_recupera_so_com_a_confirmacao() {
    let s = Servidor::novo();
    {
        let mut e = s.estado();
        (e.sabe_que_nao_sabe, e.conta, e.banco) = (true, false, false);
    }
    let c = cliente(&s);
    let erro = c.restore(&copia("bia"), &"senha-nova".into(), false).unwrap_err();
    assert!(erro.to_string().contains("Confirme a troca") && s.mudancas().is_empty());
    assert!(c.restore(&copia("bia"), &"senha-nova".into(), true).is_ok());
    assert_eq!(s.mudancas()[0].caminho, "/api/account/import");
}

#[test]
fn o_lugar_da_copia_aparece_como_a_pessoa_o_conhece() {
    let lugar = |p: &str| Saved { path: p.into(), protected: true }.place();
    assert_eq!(lugar(r"\\?\C:\Users\Bia\copia.json"), r"C:\Users\Bia\copia.json");
    assert_eq!(lugar(r"\\?\UNC\casa\fotos\copia.json"), r"\\casa\fotos\copia.json");
    assert_eq!(lugar("/home/bia/copia.json"), "/home/bia/copia.json");
}

fn copia(usuario: &str) -> Backup {
    let chave = "ab".repeat(64);
    let texto = format!(
        r#"{{"exportVersion":"2.0","user":{{"id":"7","username":"{usuario}"}},"privateKey":"{chave}"}}"#
    );
    Backup::parse(texto.into_bytes().into()).unwrap()
}

#[test]
fn cria_entra_e_sai_da_conta() {
    let s = Servidor::novo();
    (s.estado().conta, s.estado().cadastro) = (false, None);
    let c = cliente(&s);
    let conta = c.create_account("bia", &"senha \"da\" bia".into()).unwrap();
    assert!(conta.logged_in && conta.user.username == "bia");
    assert_eq!(s.mudancas()[0].corpo, json!({ "username": "bia", "password": "senha \"da\" bia" }));

    let conta = c.sign_out().unwrap();
    assert!(!conta.logged_in && conta.has_account && conta.user.username.is_empty());
    // Com a API aberta para a rede, o Agent só aceita sair com a sessão.
    assert_eq!(s.mudancas()[1].cookie, format!("bl_account_session={SESSAO}"));

    let erro = c.sign_in("bia", &"errada".into()).unwrap_err();
    assert_eq!(erro.to_string(), "O usuário ou a senha não conferem.");
    assert!(c.sign_in("bia", &"senha \"da\" bia".into()).unwrap().logged_in);
}

/// O Agent trocaria a chave de quem já tem conta, e os domínios se perderiam.
#[test]
fn nao_cria_conta_por_cima_de_outra() {
    let s = Servidor::novo();
    for (aberta, chave) in [(true, None), (false, None), (false, Some("ok")), (false, Some("ausente"))] {
        (s.estado().conta, s.estado().chave) = (aberta, chave);
        let erro = cliente(&s).create_account("bia", &"senha-da-bia".into()).unwrap_err();
        assert!(erro.to_string().starts_with("Este computador já tem uma conta."), "{erro}");
    }
    assert!(s.mudancas().is_empty());

    // Uma chave sem cadastro só é percebida pelo Agent, que recusa.
    s.estado().cadastro = None;
    let recusa = r#"{"ok":false,"error":"x","conta_existente":true}"#;
    s.estado().falhas = vec![("/api/account/register", 409, recusa.into())];
    let erro = cliente(&s).create_account("bia", &"senha-da-bia".into()).unwrap_err();
    assert!(erro.to_string().starts_with("Este computador já tem uma conta."), "{erro}");
    assert_eq!(s.mudancas()[0].corpo, json!({ "username": "bia", "password": "senha-da-bia" }));
}

#[test]
fn entende_a_situacao_da_chave() {
    let s = Servidor::novo();
    let c = cliente(&s);
    assert_eq!(c.account().unwrap().key, KeyState::Good);
    s.estado().conta = false;
    for (chave, esperado, entrada) in [
        (Some("ok"), KeyState::Good, None),
        (Some("ausente"), KeyState::Missing, Some(KeyState::Missing)),
        (Some("danificada"), KeyState::Damaged, Some(KeyState::Damaged)),
        (Some("outra"), KeyState::Foreign, Some(KeyState::Foreign)),
        (Some("novidade"), KeyState::Unknown, None),
        (None, KeyState::Unknown, None),
    ] {
        (s.estado().conta, s.estado().chave) = (false, chave);
        let conta = c.account().unwrap();
        assert!(conta.has_account && conta.key == esperado, "{chave:?}");
        assert_eq!(conta.key.lost(), entrada.is_some());
        let erro = c.sign_in("ana", &"senha-da-ana".into()).err();
        assert_eq!(erro, entrada.map(ApiError::KeyLost), "{chave:?}");
    }
    // Um valor fora do formato não esconde a conta.
    for valor in ["null", "7", "{}"] {
        let texto = format!(r#"{{"has_account":true,"chave":{valor}}}"#);
        s.estado().falhas = vec![("/api/account/me", 200, texto)];
        let conta = c.account().unwrap();
        assert!(conta.has_account && conta.key == KeyState::Unknown);
    }
    // O texto da versão 0.1.33 para a chave de outra conta.
    let texto = r#"{"error":"a chave deste computador não corresponde à conta"}"#;
    s.estado().falhas = vec![("/api/account/login", 401, texto.into())];
    let erro = c.sign_in("ana", &"x".into()).unwrap_err();
    assert_eq!(erro, ApiError::KeyLost(KeyState::Foreign));
}

#[test]
fn so_troca_a_conta_que_perdeu_a_chave() {
    let s = Servidor::novo();
    let c = cliente(&s);
    s.estado().conta = false;
    for chave in [None, Some("ok"), Some("novidade")] {
        s.estado().chave = chave;
        assert!(c.replace_account("ana", &"senha-nova".into(), KeyState::Missing).is_err(), "{chave:?}");
    }
    assert!(s.mudancas().is_empty());
    for chave in ["ausente", "danificada", "outra"] {
        (s.estado().conta, s.estado().chave) = (false, Some(chave));
        let conta = c.replace_account("ana", &"senha-nova".into(), KeyState::Missing).unwrap();
        assert!(conta.logged_in && conta.key == KeyState::Good);
        let enviado = s.mudancas().pop().unwrap();
        assert_eq!(
            enviado.corpo,
            json!({ "username": "ana", "password": "senha-nova", "substituir_conta": true, "chave_perdida": true })
        );
    }

    // A chave voltou entre a conferência e o envio: o Agent recusa a troca.
    (s.estado().conta, s.estado().chave) = (false, Some("ok"));
    let antes = s.mudancas().len();
    s.estado().falhas = vec![("/api/account/me", 200, r#"{"has_account":true,"chave":"ausente"}"#.into())];
    let erro = c.replace_account("bia", &"senha-nova".into(), KeyState::Missing).unwrap_err();
    assert_eq!(erro.to_string(), "A conta deste computador está funcionando; nada foi trocado. Entre nela.");
    assert_eq!(s.mudancas().len(), antes + 1);
    assert_eq!(s.estado().cadastro.as_ref().unwrap().0, "ana");
}

#[test]
fn chave_sem_cadastro_tem_aviso_e_envio_proprios() {
    let s = Servidor::novo();
    let c = cliente(&s);
    (s.estado().conta, s.estado().cadastro, s.estado().chave) = (false, None, Some("sem_cadastro"));
    let conta = c.account().unwrap();
    assert!(!conta.has_account && conta.key == KeyState::Unregistered);
    let senha = || "senha-nova".into();
    // Nem a criação comum, nem a confirmação de outro aviso, nem recuperar sem aceitar a troca.
    assert_eq!(c.create_account("bia", &senha()).unwrap_err(), ApiError::KeyLost(KeyState::Unregistered));
    assert!(c.replace_account("bia", &senha(), KeyState::Missing).is_err());
    assert!(c.restore(&copia("bia"), &senha(), false).is_err());
    assert!(s.mudancas().is_empty());
    assert!(c.replace_account("bia", &senha(), KeyState::Unregistered).unwrap().logged_in);
    assert_eq!(
        s.mudancas()[0].corpo,
        json!({ "username": "bia", "password": "senha-nova", "substituir_conta": true })
    );

    // Sem o campo não se sabe se há uma chave: nada de troca.
    (s.estado().conta, s.estado().cadastro, s.estado().chave) = (false, None, None);
    assert!(c.replace_account("bia", &senha(), KeyState::Unregistered).is_err());
    assert_eq!(s.mudancas().len(), 1);
}

#[test]
fn sem_a_chave_recuperar_nao_pede_para_aceitar_perdas() {
    let s = Servidor::novo();
    for (chave, livre) in [("ausente", true), ("danificada", true), ("outra", false)] {
        (s.estado().conta, s.estado().chave) = (false, Some(chave));
        let resultado = cliente(&s).restore(&copia("ana"), &"senha-nova".into(), false);
        assert_eq!(resultado.is_ok(), livre, "{chave}");
    }
}

#[test]
fn senha_do_destino_fica_no_agent() {
    const REAL: &str = "http://ana:senha-guardada@192.168.0.40:8080";
    let s = Servidor::novo();
    s.estado().dominios.push(dominio("loja.bl", &[]));
    s.estado().sites = vec![json!({ "host": "loja.bl", "type": "proxy", "upstream": REAL, "enabled": true })];
    let (servico, rx) = servico(&s.url);
    servico.portfolio();
    let Event::Portfolio(Ok(p)) = espera(&rx) else { panic!() };
    assert!(!format!("{p:?}").contains("senha-guardada"));

    // Desligar devolve a máscara, e o Agent mantém a senha.
    servico.save(p.switch("loja.bl", false), String::new());
    assert!(matches!(espera(&rx), Event::Saved(Ok(_))));
    assert_eq!(s.estado().sites[0]["upstream"], REAL);
    assert_eq!(s.estado().sites[0]["enabled"], false);

    // O destino mudou em outro lugar: a recusa chega em linguagem comum.
    s.estado().sites[0]["upstream"] = json!("http://ana:outra@192.168.0.41:8080");
    servico.save(p.switch("loja.bl", true), String::new());
    let Event::Saved(Err(e)) = espera(&rx) else { panic!() };
    assert!(e.contains("painel completo") && !e.contains("***"), "{e}");
}

#[test]
fn recupera_a_conta_pela_copia() {
    let s = Servidor::novo();
    s.estado().conta = false;
    let c = cliente(&s);
    assert!(c.restore(&copia("bia"), &"senha-nova".into(), false).is_err(), "falta confirmar a troca");
    // O Agent trocaria a chave antes de recusar uma senha comprida.
    assert!(c.restore(&copia("bia"), &"x".repeat(73).as_str().into(), true).is_err());
    assert!(s.mudancas().is_empty());

    let conta = c.restore(&copia("bia"), &"senha-nova".into(), true).unwrap();
    assert_eq!(conta.user.username, "bia");
    let corpo = &s.mudancas()[0].corpo;
    assert_eq!((&corpo["password"], &corpo["backup"]["user"]["id"]), (&json!("senha-nova"), &json!("7")));
}

#[test]
fn ajustes_dizem_como_a_situacao_ficou() {
    let s = Servidor::novo();
    let c = cliente(&s);
    assert!(c.set_dns(false).unwrap() && !c.status().unwrap().system.uses_buscalogo_dns);
    assert!(c.set_autostart(true).unwrap() && c.status().unwrap().autostart);
    assert_eq!(c.install_trust().unwrap(), (true, true));
    // Aceito, mas sem efeito.
    for (rota, corpo) in [
        ("/api/dns/", r#"{"ok":true,"system":{"uses_buscalogo_dns":false}}"#),
        ("/api/autostart/", r#"{"ok":true,"enabled":false}"#),
        (
            "/api/ca/install-trust",
            r#"{"ok":true,"system_trust_installed":true,"system_warning":"x","browsers_warning":"y"}"#,
        ),
    ] {
        s.estado().falhas.push((rota, 200, corpo.into()));
    }
    assert!(!c.set_dns(true).unwrap() && !c.set_autostart(true).unwrap());
    assert_eq!(c.install_trust().unwrap(), (false, false));
}

#[test]
fn ajustes_levam_a_sessao_se_houver() {
    let s = Servidor::novo();
    cliente(&s).set_dns(true).unwrap();
    assert_eq!(s.mudancas()[0].cookie, format!("bl_account_session={SESSAO}"));
    // Sem conta também funcionam.
    s.estado().conta = false;
    cliente(&s).set_dns(true).unwrap();
    assert_eq!(s.mudancas()[1].cookie, "");
}

#[test]
fn recusa_da_senha_vira_frase_simples() {
    let s = Servidor::novo();
    for (codigo, bruto, texto) in [
        (500, "desativar DNS sistema: exit status 126", "não foi confirmada"),
        (500, "ativar DNS sistema: signal: killed ()", "O tempo para confirmar a senha"),
        (500, "ativar autostart: open x: permission denied", "não conseguiu concluir"),
    ] {
        s.estado().falhas = vec![("/api/dns/", codigo, json!({ "error": bruto }).to_string())];
        let erro = cliente(&s).set_dns(true).unwrap_err().to_string();
        assert!(erro.contains(texto), "{erro}");
        assert!(!erro.contains("exit") && !erro.contains("denied"), "{erro}");
    }
}

#[test]
fn https_em_outra_porta_ou_desligado_nao_e_o_mesmo_que_parado() {
    use buscalogo_agent_ui::api::models::{Https, Status};
    let estado = |web: &str, tls: &str| {
        let texto = format!(r#"{{"web":{web},"config":{{"web":{{"tls":{tls}}}}}}}"#);
        serde_json::from_str::<Status>(&texto).unwrap().https()
    };
    let padrao = r#"{"enabled":true,"port":443,"mode":"ca"}"#;
    assert_eq!(estado("null", padrao), Https::Working);
    assert_eq!(estado(r#"{"tls_running":true,"tls_port":443}"#, padrao), Https::Working);
    assert_eq!(estado(r#"{"tls_running":true,"tls_port":8443}"#, padrao), Https::Moved);
    assert_eq!(estado(r#"{"tls_running":false}"#, padrao), Https::Stopped);
    assert_eq!(estado(r#"{"tls_running":false}"#, r#"{"enabled":false,"port":443}"#), Https::Disabled);
}

#[test]
fn sem_conta_so_quando_o_agent_tem_certeza() {
    let s = Servidor::novo();
    let c = cliente(&s);
    (s.estado().cadastro, s.estado().conta) = (None, false);
    assert!(!c.account().unwrap().has_account);

    // O banco não abriu, com o Agent dizendo ou não onde guarda a conta.
    s.estado().banco = false;
    for guarda in [Some("couchdb"), None] {
        s.estado().guarda = guarda;
        assert_eq!(c.account().unwrap_err(), ApiError::AccountUnread);
        assert_eq!(c.create_account("bia", &"senha-da-bia".into()).unwrap_err(), ApiError::AccountUnread);
    }
    // No Windows a conta fica em arquivo, e o banco não importa.
    s.estado().guarda = Some("file");
    assert!(!c.account().unwrap().has_account);

    for corpo in [
        r#"{"ok":true}"#,
        r#"{"ok":true,"has_account":null}"#,
        r#"{"ok":true,"logged_in":false,"setup_required":false,"conta_indisponivel":true,"error":"x"}"#,
        r#"{"ok":true,"has_account":false,"conta_indisponivel":true}"#,
        r#"{"ok":true,"has_account":false,"logged_in":false,"locked":true,"error":"serviço de conta indisponível"}"#,
    ] {
        s.estado().falhas = vec![("/api/account/me", 200, corpo.to_owned())];
        assert_eq!(c.account().unwrap_err(), ApiError::AccountUnread, "{corpo}");
    }
    s.estado().falhas = vec![("/api/account/me", 503, r#"{"error":"iniciando"}"#.to_owned())];
    assert!(c.account().is_err());
    assert!(!s.estado().pedidos.iter().any(|p| p.metodo == "POST"));
}

#[test]
fn login_required_quer_dizer_que_ha_conta() {
    let s = Servidor::novo();
    s.estado().estranho = true;
    let conta = cliente(&s).account().unwrap();
    assert!(conta.has_account && !conta.logged_in);
    let corpo = r#"{"ok":true,"has_account":false,"logged_in":false,"login_required":true}"#;
    s.estado().falhas = vec![("/api/account/me", 200, corpo.to_owned())];
    assert!(cliente(&s).account().unwrap().has_account);
}
