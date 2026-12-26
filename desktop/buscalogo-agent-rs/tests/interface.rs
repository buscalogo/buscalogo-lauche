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
        use egui::accesskit::Role;
        let tipo = if campo.contains("enha") { Role::PasswordInput } else { Role::TextInput };
        self.0.get_by_role_and_label(tipo, campo).focus();
        self.0.step();
        self.0.get_by_role_and_label(tipo, campo).type_text(texto);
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

#[derive(Debug)]
struct Solto(std::path::PathBuf);

impl egui::DroppedFile for Solto {
    fn path(&self) -> &std::path::Path {
        &self.0
    }

    fn bytes(&self) -> Result<Vec<u8>, String> {
        std::fs::read(&self.0).map_err(|e| e.to_string())
    }
}

impl Tela {
    /// Solta um arquivo na janela.
    fn solta(&mut self, arquivo: &std::path::Path) {
        self.0.input_mut().dropped_files.push(std::sync::Arc::new(Solto(arquivo.to_owned())));
        self.0.step();
    }

    /// Liga ou desliga uma chave.
    fn alterna(&mut self, texto: &str) {
        self.espera(texto);
        self.0.get_by_role_and_label(egui::accesskit::Role::Switch, texto).click();
        self.0.step();
        self.0.step();
    }

    /// O último endereço aberto no navegador.
    fn navegador(&self) -> Option<String> {
        self.0.output().platform_output.commands.iter().find_map(|c| match c {
            egui::OutputCommand::OpenUrl(u) => Some(u.url.clone()),
            _ => None,
        })
    }
}

#[test]
fn primeira_conta_e_copia_de_seguranca() {
    let s = Servidor::novo();
    (s.estado().conta, s.estado().cadastro) = (false, None);
    let mut t = Tela::nova(&s.url);
    t.clica("Criar minha conta");
    t.escreve("Nome de usuário", "Bia");
    t.escreve("Senha nova", "senha-da-bia");
    t.escreve("Repita a senha", "outra-senha");
    t.clica("Criar conta");
    t.espera("As duas senhas estão diferentes.");
    assert!(s.mudancas().is_empty());
    t.escreve("Repita a senha", "");
    // Sair da tela esquece as senhas; preenche tudo de novo.
    t.clica("Meus domínios");
    t.clica("Ir para Minha conta");
    t.escreve("Nome de usuário", "Bia");
    t.escreve("Senha nova", "senha-da-bia");
    t.escreve("Repita a senha", "senha-da-bia");
    t.clica("Criar conta");
    t.espera("Conta criada.");
    t.espera("Você entrou como bia");
    assert_eq!(s.mudancas()[0].corpo, json!({ "username": "bia", "password": "senha-da-bia" }));
    // Nem a senha nem o tamanho dela ficam em algum lugar da tela.
    assert!(!format!("{:?}", t.0.root()).contains("senha-da-bia"));

    // A cópia vai do Agent para o navegador, sem passar pelo app.
    t.0.get_by_role_and_label(egui::accesskit::Role::Button, "Salvar a cópia de segurança").click();
    t.0.step();
    assert_eq!(t.navegador(), Some(format!("{}/api/account/export", s.url)));
    t.clica("Já guardei o arquivo");
    t.espera("Você disse que já guardou a cópia desta conta.");
    assert!(!s.estado().pedidos.iter().any(|p| p.caminho.contains("export")));
}

#[test]
fn entra_e_sai_da_conta() {
    let s = Servidor::novo();
    s.estado().conta = false;
    let mut t = Tela::nova(&s.url);
    t.clica("Entrar na conta");
    t.espera("Esqueceu a senha?");
    t.escreve("Nome de usuário", "ana");
    t.escreve("Senha", "errada");
    t.clica("Entrar na conta");
    t.espera("O usuário ou a senha não conferem.");
    t.escreve("Senha", "senha-da-ana");
    t.clica("Entrar na conta");
    t.espera("Você entrou como ana");
    t.clica("Sair da conta");
    assert!(s.estado().conta, "o primeiro clique só pede confirmação");
    t.clica("Sair agora");
    t.espera("Você saiu da conta.");
    t.espera("Esqueceu a senha?");
}

#[test]
fn recupera_com_o_arquivo_solto_na_janela() {
    let s = Servidor::novo();
    s.estado().conta = false;
    let pasta = std::env::temp_dir().join(format!("buscalogo-ui-copia-{}", std::process::id()));
    std::fs::create_dir_all(&pasta).unwrap();
    let (ruim, boa) = (pasta.join("foto.json"), pasta.join("buscalogo-backup-bia.json"));
    std::fs::write(&ruim, "{}").unwrap();
    let chave = "ab".repeat(64);
    std::fs::write(&boa, format!(r#"{{"user":{{"id":"7","username":"bia"}},"privateKey":"{chave}"}}"#))
        .unwrap();

    let mut t = Tela::nova(&s.url);
    t.espera("Tudo funcionando");
    t.clica("Minha conta");
    t.clica("Usar a cópia de segurança");
    t.solta(&ruim);
    t.espera("Esse arquivo não é uma cópia de segurança do BuscaLogo Agent.");
    t.solta(&boa);
    t.espera("Conta bia");
    t.escreve("Senha nova", "senha-nova");
    t.escreve("Repita a senha", "senha-nova");
    t.clica("Recuperar a conta");
    assert!(s.mudancas().is_empty(), "falta aceitar a troca");
    t.alterna("Entendi, pode usar a conta do arquivo");
    t.clica("Recuperar a conta");
    t.espera("Você entrou como bia");
    assert_eq!(s.mudancas().len(), 1);
    std::fs::remove_dir_all(pasta).unwrap();
}

#[test]
fn sem_a_chave_oferece_a_copia_e_outra_conta() {
    let s = Servidor::novo();
    (s.estado().conta, s.estado().chave) = (false, Some("ausente"));
    let mut t = Tela::nova(&s.url);
    t.espera("Sem a chave");
    t.clica("Meus domínios");
    t.espera("Falta a chave da sua conta");
    t.clica("Ir para Minha conta");
    t.espera("A chave da sua conta não está neste computador");
    t.clica("Usar a cópia de segurança");
    t.espera("Recuperar a conta");
    t.clica("← Voltar");

    t.clica("Não tenho a cópia: criar outra conta");
    t.espera("O que você perde");
    t.escreve("Nome de usuário", "ana");
    t.escreve("Senha nova", "senha-nova");
    t.escreve("Repita a senha", "senha-nova");
    t.clica("Criar outra conta");
    // Enter no último campo também não basta.
    t.0.key_press(egui::Key::Enter);
    t.0.step();
    assert!(!t.tem("O nome de usuário precisa"));
    t.escreve("Para confirmar, escreva TROCAR", "troca");
    t.clica("Criar outra conta");
    std::thread::sleep(Duration::from_millis(200));
    assert!(s.mudancas().is_empty(), "a palavra ainda não está completa");
    t.escreve("Para confirmar, escreva TROCAR", "r");
    t.clica("Criar outra conta");
    t.espera("Você entrou como ana");
    let enviado = s.mudancas();
    assert_eq!(enviado.len(), 1);
    assert_eq!(enviado[0].corpo["substituir_conta"], true);
    assert_eq!(enviado[0].corpo["chave_perdida"], true);
}

#[test]
fn cada_problema_da_chave_tem_a_sua_explicacao() {
    let s = Servidor::novo();
    s.estado().conta = false;
    let mut t = Tela::nova(&s.url);
    t.clica("Entrar na conta");
    for (chave, titulo) in [
        ("danificada", "A chave da sua conta está danificada"),
        ("outra", "A chave deste computador é de outra conta"),
        ("ausente", "A chave da sua conta não está neste computador"),
    ] {
        s.estado().chave = Some(chave);
        t.espera(titulo);
        assert!(t.tem("Não tenho a cópia: criar outra conta"));
    }
    // A chave voltou enquanto a pessoa estava na tela de criar outra conta.
    t.clica("Não tenho a cópia: criar outra conta");
    t.espera("O que você perde");
    s.estado().chave = Some("ok");
    t.espera("Esqueceu a senha?");
    assert!(!t.tem("criar outra conta") && !t.tem("O que você perde"));
}

#[test]
fn entrada_recusada_pela_chave_leva_a_copia() {
    // A versão 0.1.33 não informa a situação da chave, e a 0.1.34 pode
    // percebê-la só na entrada.
    let recusas = [
        (None, 401, r#"{"error":"a chave deste computador não corresponde à conta"}"#),
        (Some("ok"), 409, r#"{"error":"x","chave_ausente":true,"chave_danificada":false}"#),
        (Some("ok"), 409, r#"{"error":"x","chave_ausente":true,"chave_danificada":true}"#),
    ];
    for (chave, codigo, corpo) in recusas {
        let s = Servidor::novo();
        (s.estado().conta, s.estado().chave) = (false, chave);
        s.estado().falhas = vec![("/api/account/login", codigo, corpo.into())];
        let mut t = Tela::nova(&s.url);
        t.clica("Entrar na conta");
        assert!(!t.tem("criar outra conta"));
        t.escreve("Nome de usuário", "ana");
        t.escreve("Senha", "senha-da-ana");
        t.clica("Entrar na conta");
        t.espera("com a cópia de segurança.");
        assert!(!t.tem("criar outra conta"), "só com a chave perdida em /me");
        t.clica("Usar a cópia de segurança");
        t.espera("O nome do arquivo começa com buscalogo-backup");
    }
}

#[test]
fn senha_no_destino_nao_aparece_nem_e_copiada() {
    for chave in [Some("ok"), None] {
        let s = Servidor::novo();
        s.estado().chave = chave;
        s.estado().dominios.push(dominio("loja.bl", &[&format!("bl1 app AAAA {ENDERECO}")]));
        s.estado().sites = vec![
            json!({ "host": "loja.bl", "type": "proxy", "upstream": "http://ana:segredo@127.0.0.1:1", "enabled": true }),
        ];
        let mut t = Tela::nova(&s.url);
        t.espera("Tudo funcionando");
        t.clica("Meus domínios");
        t.clica("Configurar");
        t.espera("Abre o programa da porta 1 deste computador");
        // O primeiro "Mudar" é o do próprio domínio.
        t.0.get_all_by_role_and_label(egui::accesskit::Role::Button, "Mudar").next().unwrap().click();
        t.0.step();
        t.espera("O programa atual usa uma senha");
        t.clica("Salvar");
        t.espera("Escreva a porta do programa");
        let tela = format!("{:?}", t.0.root());
        assert!(!tela.contains("segredo") && !tela.contains("***"));
        t.clica("Cancelar");
        t.clica("Criar outro endereço em loja.bl");
        t.espera("Novo endereço");
        // Só a versão nova esconde a senha; na antiga a cópia ainda funciona.
        assert_eq!(t.tem("Para abrir o mesmo que loja.bl, use o painel completo"), chave.is_some());
        assert_eq!(t.tem("O mesmo que outro endereço"), chave.is_none());
        assert!(s.mudancas().is_empty());
    }
}

#[test]
fn chave_sem_cadastro_oferece_a_copia_e_outra_conta() {
    let s = Servidor::novo();
    (s.estado().conta, s.estado().cadastro, s.estado().chave) = (false, None, Some("sem_cadastro"));
    let mut t = Tela::nova(&s.url);
    t.espera("Chave sem conta");
    t.clica("Meus domínios");
    t.espera("Falta a conta desta chave");
    t.clica("Ir para Minha conta");
    t.espera("Há uma chave sem conta neste computador");
    assert!(t.tem("Usar a cópia de segurança") && !t.tem("Criar minha conta"));
    t.clica("Não tenho a cópia: criar outra conta");
    t.espera("Se houver domínios ligados a essa chave");
    t.escreve("Para confirmar, escreva TROCAR", "TROCAR");

    // Outro aviso passa a valer: a confirmação anterior não serve.
    (s.estado().cadastro, s.estado().chave) = (Some(("ana".into(), "x".into())), Some("ausente"));
    t.espera("A chave da sua conta não está neste computador");
    (s.estado().cadastro, s.estado().chave) = (None, Some("sem_cadastro"));
    t.espera("Há uma chave sem conta neste computador");
    t.clica("Não tenho a cópia: criar outra conta");
    t.escreve("Nome de usuário", "bia");
    t.escreve("Senha nova", "senha-da-bia");
    t.escreve("Repita a senha", "senha-da-bia");
    t.clica("Criar outra conta");
    std::thread::sleep(Duration::from_millis(200));
    assert!(s.mudancas().is_empty(), "falta escrever a palavra de novo");
    t.escreve("Para confirmar, escreva TROCAR", "trocar");
    t.clica("Criar outra conta");
    t.espera("Você entrou como bia");
    let corpo = &s.mudancas()[0].corpo;
    assert_eq!(corpo["substituir_conta"], true);
    assert!(corpo.get("chave_perdida").is_none());
}

#[test]
fn sem_cadastro_e_sem_a_situacao_da_chave_so_cria_a_primeira() {
    let s = Servidor::novo();
    (s.estado().conta, s.estado().cadastro, s.estado().chave) = (false, None, None);
    let mut t = Tela::nova(&s.url);
    t.clica("Criar minha conta");
    t.espera("Já tem uma conta em outro computador?");
    assert!(!t.tem("criar outra conta"));
}

#[test]
fn situacao_mostra_rede_certificados_e_versao() {
    let s = Servidor::novo();
    s.estado().atualizacao = true;
    s.estado().certificado = vec!["loja.bl".into(), "*.loja.bl".into()];
    let site = |host: &str, ligado: bool| json!({ "host": host, "type": "proxy", "upstream": "http://127.0.0.1:1", "enabled": ligado });
    s.estado().sites = vec![site("loja.bl", true), site("Nova.bl", true), site("parado.bl", false)];
    let mut t = Tela::nova(&s.url);
    t.espera("Tudo funcionando");
    let certificado =
        |s: &Servidor| s.estado().pedidos.iter().filter(|p| p.caminho == "/api/ca/status").count();
    assert_eq!(certificado(&s), 0, "a consulta demorada só é feita nesta tela");
    t.clica("Situação");
    t.espera("Certificado válido até 31/12/2099");
    for texto in [
        ENDERECO,
        "6 vizinhos conectados",
        "Conectado há 8 horas, por 3 caminhos",
        "Sem resposta agora: 1 caminho.",
        "Tem certificado",
        "Sem certificado: o navegador vai avisar",
        "Este computador confia",
        "A versão 0.1.31 está disponível",
        "Última verificação há 1 hora.",
    ] {
        assert!(t.tem(texto), "{texto}");
    }
    assert!(!t.tem("parado.bl"));
    t.clica("Copiar");
    t.espera("Copiado");
    t.0.get_by_role_and_label(egui::accesskit::Role::Button, "Atualizar no painel completo").click();
    t.0.step();
    assert_eq!(t.navegador(), Some(format!("{}/", s.url)));
    assert_eq!(certificado(&s), 1);
    assert!(s.mudancas().is_empty());
}

#[test]
fn situacao_avisa_o_que_falta() {
    let s = Servidor::novo();
    s.estado().confianca = false;
    s.estado().conectado = false;
    let mut t = Tela::nova(&s.url);
    t.clica("Situação");
    t.espera("ainda não confia nos certificados");
    assert!(t.tem("Nenhum vizinho ainda") && t.tem("Nenhum site ligado"));

    s.estado().sites = vec![
        json!({ "host": "loja.bl", "type": "proxy", "upstream": "http://127.0.0.1:1", "enabled": true }),
    ];
    (s.estado().certificado, s.estado().validade) = (vec!["loja.bl".into()], "2026-01-02T10:00:00Z".into());
    let mut t = Tela::nova(&s.url);
    t.clica("Situação");
    t.espera("O certificado venceu em 02/01/2026");
    assert!(!t.tem("Tem certificado"));
    s.estado().sites.clear();

    // Uma versão que não informa a confiança, e uma consulta que falha.
    for (codigo, corpo, texto) in
        [(200, r#"{"ready":true}"#, "Nenhum site ligado"), (500, "{}", "Não foi possível conferir")]
    {
        s.estado().falhas = vec![("/api/ca/status", codigo, corpo.into())];
        let mut t = Tela::nova(&s.url);
        t.clica("Situação");
        t.espera(texto);
        assert!(!t.tem("confia nos certificados"));
    }
}
