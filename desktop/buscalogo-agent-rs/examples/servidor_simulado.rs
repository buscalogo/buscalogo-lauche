//! Agent simulado para abrir a janela sem um Agent de verdade.
//!
//! `cargo run --example servidor_simulado -- 19970 [cenario]`
//! Cenários: normal, vazio, muitos, sem-conta, conta-fechada, dns,
//! desconectado, sem-dns, lento, atualizacao, chave-ausente, chave-danificada,
//! chave-outra, chave-sem-cadastro, chave-recusada (só ao entrar),
//! senha-no-destino, sem-confianca, versao-antiga (sem os campos da 0.1.34),
//! banco-parado (a conta não pode ser lida até reparar), senha-negada (nenhum
//! ajuste é aceito), sem-reinicio (instala e continua na versão velha), manual
//! (não se atualiza sozinho), sem-https, porta-ocupada.

#[path = "../tests/apoio/servidor.rs"]
mod servidor;

use std::net::TcpListener;
use std::time::Duration;

use serde_json::json;
use servidor::{OUTRO, Servidor, dominio};

fn main() {
    let mut args = std::env::args().skip(1);
    let porta = args.next().unwrap_or_else(|| "19970".into());
    let cenario = args.next().unwrap_or_else(|| "normal".into());
    let s = Servidor::em(&format!("127.0.0.1:{porta}"));
    // Um programa que responde, em uma porta livre.
    let programa = TcpListener::bind("127.0.0.1:0").expect("porta livre");
    let vivo = format!("http://{}", programa.local_addr().expect("endereço"));
    {
        let mut e = s.estado();
        let site = |host: &str, destino: &str, ligado: bool| json!({ "host": host, "type": "proxy", "upstream": destino, "enabled": ligado });
        if cenario != "vazio" {
            e.dominios.push(dominio(
                "padaria.bl",
                &[
                    "bl1 www ALIAS padaria.bl",
                    "bl1 loja AAAA 202:1111:2222:3333::1",
                    &format!("bl1 filial AAAA {OUTRO}"),
                ],
            ));
            e.dominios.push(dominio("cameras.lo", &[]));
            e.dominios.push(dominio("fotos-da-familia.bl", &[]));
            e.dominios.push(dominio("quintal.bl", &[]));
            e.sites = vec![
                site("padaria.bl", &vivo, true),
                site("www.padaria.bl", &vivo, true),
                site("loja.padaria.bl", "http://127.0.0.1:1", true),
                site("cameras.lo", "http://192.168.0.40:8080", false),
                json!({ "host": "fotos-da-familia.bl", "type": "static", "enabled": true }),
            ];
            e.certificado = vec!["padaria.bl".into(), "www.padaria.bl".into(), "loja.padaria.bl".into()];
        }
        match cenario.as_str() {
            "muitos" => {
                for i in 1..=12 {
                    e.dominios.push(dominio(&format!("um-nome-bem-comprido-para-testar-a-tela-{i}.bl"), &[]));
                }
            }
            "sem-conta" => (e.conta, e.cadastro) = (false, None),
            "conta-fechada" => e.conta = false,
            "chave-ausente" => (e.conta, e.chave) = (false, Some("ausente")),
            "chave-danificada" => (e.conta, e.chave) = (false, Some("danificada")),
            "chave-outra" => (e.conta, e.chave) = (false, Some("outra")),
            "chave-sem-cadastro" => (e.conta, e.cadastro, e.chave) = (false, None, Some("sem_cadastro")),
            "chave-recusada" => {
                e.conta = false;
                let recusa = r#"{"error":"x","chave_ausente":true,"chave_danificada":false}"#;
                e.falhas = vec![("/api/account/login", 409, recusa.into())];
            }
            "senha-no-destino" => {
                let destino = "http://ana:senha-de-exemplo@192.168.0.40:8080";
                e.sites[0]["upstream"] = json!(destino);
                e.sites[1]["upstream"] = json!(destino);
            }
            "sem-confianca" => {
                e.confianca = false;
                e.validade = "2026-01-02T10:00:00Z".into();
            }
            "versao-antiga" => (e.conta, e.chave) = (false, None),
            // Como o BuscaLogo DNS 0.1.35 no Windows.
            "dns" => {
                e.cliente_leve = true;
                e.sistema = "windows";
                (e.versao, e.https) = ("0.1.35", false);
                e.navegadores.clear();
                e.dominios.clear();
                e.sites = vec![json!({ "host": "buscalogo.bl", "type": "static", "enabled": true })];
                e.certificado.clear();
            }
            "desconectado" => e.conectado = false,
            "sem-dns" => e.dns = false,
            // A janela espera um minuto antes de oferecer o reparo.
            "banco-parado" => {
                (e.sabe_que_nao_sabe, e.conta, e.banco) = (true, false, false);
                e.reparo = Duration::from_secs(20);
            }
            "lento" => e.demora = Duration::from_secs(5),
            "atualizacao" => {
                (e.atualizacao, e.reinicio) = (true, Some(Duration::from_secs(8)));
            }
            "sem-reinicio" => (e.atualizacao, e.reinicio) = (true, None),
            "manual" => (e.atualizacao, e.instalavel) = (true, false),
            "sem-https" => e.https = false,
            "porta-ocupada" => e.porta_https = 8443,
            "senha-negada" => {
                (e.dns, e.confianca, e.atualizacao) = (false, false, true);
                let recusa = r#"{"error":"setcap cap_net_bind_service: exit status 126 ()"}"#;
                e.falhas = ["/api/dns/", "/api/ca/install-trust", "/api/autostart/", "/api/update/install"]
                    .map(|rota| (rota, 500, recusa.to_owned()))
                    .to_vec();
            }
            _ => {}
        }
    }
    println!("{}", s.url);
    loop {
        std::thread::park();
    }
}
