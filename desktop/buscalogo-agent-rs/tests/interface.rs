//! A interface de ponta a ponta contra um Agent simulado: cliques e texto pela
//! árvore de acessibilidade, sem janela.

#[path = "apoio/servidor.rs"]
mod servidor;

use std::net::TcpListener;
use std::sync::mpsc::channel;
use std::time::{Duration, Instant};

use buscalogo_agent_ui::api::Client;
use buscalogo_agent_ui::config::{Appearance, Config, Store};
use buscalogo_agent_ui::desktop::Desktop;
use buscalogo_agent_ui::service::Service;
use buscalogo_agent_ui::ui::{App, Parts, setup};
use egui_kittest::Harness;
use egui_kittest::kittest::Queryable;
use serde_json::json;
use servidor::{ENDERECO, Servidor, dominio};

struct Tela(Harness<'static, App>);

impl Tela {
    fn nova(url: &str) -> Self {
        let (tx, events) = channel();
        let service = Service::new(Client::new(url.to_owned()), tx, || {});
        let store = Store::at(None);
        let app = App::new(Parts {
            store,
            config: Config::default(),
            service,
            events,
            desktop: Desktop::default(),
        });
        let mut pronto = false;
        let desenha = move |ui: &mut egui::Ui, app: &mut App| {
            if !std::mem::replace(&mut pronto, true) {
                setup(ui.ctx(), Appearance::Escuro);
            }
            app.background(Duration::from_millis(300));
            app.draw(ui);
        };
        let tamanho = egui::vec2(1000.0, 1400.0);
        Self(Harness::builder().with_size(tamanho).build_ui_state(desenha, app))
    }

    fn tem(&self, texto: &str) -> bool {
        self.0.query_all_by_label_contains(texto).next().is_some()
    }

    fn espera(&mut self, texto: &str) {
        let inicio = Instant::now();
        while !self.tem(texto) {
            assert!(inicio.elapsed() < Duration::from_secs(10), "não apareceu: {texto}\n{:?}", self.0.root());
            std::thread::sleep(Duration::from_millis(10));
            self.0.step();
        }
    }

    fn clica(&mut self, texto: &str) {
        self.espera(texto);
        self.0.get_by_role_and_label(egui::accesskit::Role::Button, texto).click();
        self.0.step();
        self.0.step();
    }

    fn escreve(&mut self, campo: &str, texto: &str) {
        self.0.get_by_role_and_label(egui::accesskit::Role::TextInput, campo).focus();
        self.0.step();
        self.0.get_by_role_and_label(egui::accesskit::Role::TextInput, campo).type_text(texto);
        self.0.step();
        self.0.step();
    }
}

#[test]
fn inicio_mostra_a_situacao() {
    let s = Servidor::novo();
    s.estado().atualizacao = true;
    let mut t = Tela::nova(&s.url);
    t.espera("Tudo funcionando");
    for texto in ["6 vizinhos na rede", ENDERECO, "Funcionando", "ana", "0.1.30", "Nova versão 0.1.31"] {
        assert!(t.tem(texto), "{texto}");
    }
    assert!(s.mudancas().is_empty());
}

#[test]
fn agent_desligado_e_depois_ligado() {
    let porta = TcpListener::bind("127.0.0.1:0").unwrap().local_addr().unwrap().to_string();
    let mut t = Tela::nova(&format!("http://{porta}"));
    t.espera("O Agent não está em execução");
    t.espera("Tentar de novo");
    let _s = Servidor::em(&porta);
    // Sem clicar: a tela se atualiza sozinha.
    t.espera("Tudo funcionando");
}

#[test]
fn procura_registra_e_escolhe_o_que_abre() {
    let s = Servidor::novo();
    let programa = TcpListener::bind("127.0.0.1:0").unwrap();
    let porta = programa.local_addr().unwrap().port().to_string();
    let mut t = Tela::nova(&s.url);
    t.espera("Tudo funcionando");
    t.clica("Meus domínios");
    t.espera("Você ainda não tem domínios");

    t.escreve("Nome do domínio", "ocupado");
    t.clica("Procurar");
    t.espera("ocupado.bl já tem dono.");
    t.escreve("Nome do domínio", "2");
    t.clica("Procurar");
    t.espera("ocupado2.bl está livre");
    assert!(s.mudancas().is_empty(), "procurar não muda nada");
    t.clica("Registrar ocupado2.bl");
    t.espera("Pronto, ocupado2.bl é seu.");
    t.espera("O que abre em ocupado2.bl?");

    t.escreve("Porta do programa", &porta);
    t.clica("Salvar");
    t.espera("ocupado2.bl foi salvo.");
    let enviado = s.mudancas();
    assert_eq!(enviado.len(), 2);
    assert_eq!(enviado[0].corpo, json!({ "domain": "ocupado2.bl" }));
    assert_eq!(
        enviado[1].corpo,
        json!({ "host": "ocupado2.bl", "type": "proxy", "upstream": format!("http://127.0.0.1:{porta}"), "enabled": true })
    );
}

#[test]
fn programa_fechado_pede_confirmacao() {
    let s = Servidor::novo();
    s.estado().dominios.push(dominio("loja.bl", &[]));
    let porta = TcpListener::bind("127.0.0.1:0").unwrap().local_addr().unwrap().port().to_string();
    let mut t = Tela::nova(&s.url);
    t.espera("Tudo funcionando");
    t.clica("Meus domínios");
    t.clica("Configurar");
    t.clica("Escolher");
    t.escreve("Porta do programa", &porta);
    t.clica("Salvar");
    t.espera("Nada respondeu aí.");
    assert!(s.mudancas().is_empty());
    t.clica("Salvar assim mesmo");
    t.espera("loja.bl foi salvo.");
    assert_eq!(s.mudancas().len(), 1);
}

#[test]
fn cria_e_exclui_um_subdominio() {
    let s = Servidor::novo();
    s.estado().dominios.push(dominio("loja.bl", &["bl1 www ALIAS loja.bl"]));
    let mut t = Tela::nova(&s.url);
    t.espera("Tudo funcionando");
    t.clica("Meus domínios");
    t.clica("Configurar");
    t.clica("Criar outro endereço em loja.bl");
    t.escreve("Nome", "radio");
    t.espera("Outro computador da rede BuscaLogo");
    t.0.get_by_role_and_label(egui::accesskit::Role::RadioButton, "Outro computador da rede BuscaLogo")
        .click();
    t.0.step();
    t.0.step();
    t.escreve("Endereço ou nome do computador", "musica.bl");
    t.clica("Salvar");
    t.espera("radio.loja.bl foi salvo.");
    let txt = &s.mudancas()[0].corpo["txt"];
    assert_eq!(*txt, json!(["bl1 radio ALIAS musica.bl", "bl1 www ALIAS loja.bl"]));

    t.espera("Abre o mesmo que musica.bl");
    // Um campo por linha: o segundo "Mudar" é o de radio.loja.bl.
    let botoes: Vec<_> = t.0.get_all_by_role_and_label(egui::accesskit::Role::Button, "Mudar").collect();
    botoes[0].click();
    drop(botoes);
    t.0.step();
    t.clica("Excluir endereço");
    assert_eq!(s.mudancas().len(), 1, "o primeiro clique só pede confirmação");
    t.clica("Confirmar exclusão");
    t.espera("radio.loja.bl foi excluído.");
    assert_eq!(s.mudancas()[1].corpo["txt"], json!(["bl1 www ALIAS loja.bl"]));
}

#[test]
fn sem_conta_explica_e_percebe_a_entrada() {
    let s = Servidor::novo();
    s.estado().conta = false;
    let mut t = Tela::nova(&s.url);
    t.espera("Conta fechada");
    t.clica("Meus domínios");
    t.espera("Entre na sua conta");
    s.estado().conta = true;
    t.espera("Você ainda não tem domínios");
}
