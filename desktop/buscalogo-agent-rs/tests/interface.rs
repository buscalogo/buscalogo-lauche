//! A interface de ponta a ponta contra um Agent simulado: cliques e texto pela
//! árvore de acessibilidade, sem janela.

#[path = "apoio/servidor.rs"]
mod servidor;

use std::net::TcpListener;
use std::path::PathBuf;
use std::sync::mpsc::channel;
use std::sync::{Arc, Mutex};
use std::time::{Duration, Instant};

use buscalogo_agent_ui::api::Client;
use buscalogo_agent_ui::autostart::Folders;
use buscalogo_agent_ui::config::{Appearance, Config, Store};
use buscalogo_agent_ui::desktop::Desktop;
use buscalogo_agent_ui::secret::Backup;
use buscalogo_agent_ui::service::Service;
use buscalogo_agent_ui::ui::{App, Parts, setup};
use egui_kittest::Harness;
use egui_kittest::kittest::Queryable;
use serde_json::json;
use servidor::{ENDERECO, Servidor, dominio};

struct Tela(Harness<'static, App>);

impl Tela {
    fn nova(url: &str) -> Self {
        Self::com(url, |_| {})
    }

    fn com(url: &str, ajusta: impl FnOnce(&mut Service)) -> Self {
        let (tx, events) = channel();
        let mut service = Service::new(Client::new(url.to_owned()), tx, || {});
        service.patience = Duration::from_secs(3);
        ajusta(&mut service);
        let store = Store::at(None);
        let app = App::new(Parts {
            store,
            config: Config::default(),
            service,
            events,
            desktop: Desktop::default(),
            session: Default::default(),
            relaunch: None,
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
fn registrar_e_no_site_e_o_dominio_novo_aparece_sozinho() {
    let s = Servidor::novo();
    let mut t = Tela::nova(&s.url);
    t.espera("Tudo funcionando");
    t.clica("Meus domínios");
    t.espera("Você ainda não tem domínios");
    assert!(t.tem("Ele nunca recebe a sua chave") && !t.tem("Procurar"));
    t.0.get_by_role_and_label(egui::accesskit::Role::Button, "Abrir o registro.bl").click();
    t.0.step();
    assert_eq!(t.navegador().as_deref(), Some("https://registro.bl/"));
    // O que o site faz, com a janela aberta.
    s.estado().dominios.push(dominio("loja.bl", &[]));
    t.espera("loja.bl");
    assert!(!t.tem("Você ainda não tem domínios") && s.mudancas().is_empty());
}

/// O botão não leva a um site que não abre ou que o Agent recusaria.
#[test]
fn diz_o_que_falta_para_o_registro_funcionar() {
    let s = Servidor::novo();
    s.estado().dns = false;
    let mut t = Tela::nova(&s.url);
    t.clica("Meus domínios");
    t.espera("O site só abre com os endereços .bl ativados");
    assert!(!t.tem("Abrir o registro.bl"));
    t.clica("Ir para Ajustes");
    t.espera("Certificado nos navegadores");

    let s = Servidor::novo();
    s.estado().escuta = "0.0.0.0:9970";
    let mut t = Tela::nova(&s.url);
    t.clica("Meus domínios");
    t.espera("está aberto para a rede");
    assert!(!t.tem("Abrir o registro.bl") && t.tem("Abrir o painel completo"));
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
    let pasta = pasta("copia");
    let destino = Arc::new(Mutex::new(None));
    let escolha = destino.clone();
    let mut t = Tela::com(&s.url, |s| {
        s.choose_place = Arc::new(move |nome| escolha.lock().unwrap().clone().map(|p: PathBuf| p.join(nome)));
    });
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

    // Quem desiste da janela de salvar nem chega a pedir a chave ao Agent.
    let exportou = |s: &Servidor| s.estado().pedidos.iter().any(|p| p.caminho.contains("export"));
    t.clica("Salvar a cópia de segurança");
    t.espera("Nada foi salvo.");
    assert!(!exportou(&s) && !t.tem("Já guardei o arquivo"));
    *destino.lock().unwrap() = Some("/tmp".into());
    t.clica("Salvar a cópia de segurança");
    t.espera("Essa pasta é apagada quando o computador reinicia");
    *destino.lock().unwrap() = Some(pasta.clone());
    t.clica("Salvar a cópia de segurança");
    t.espera("Cópia salva em ");
    let arquivo = pasta.join("buscalogo-backup-bia.json");
    assert_eq!(Backup::read(&arquivo).unwrap().username(), "bia");
    #[cfg(unix)]
    {
        use std::os::unix::fs::PermissionsExt;
        assert_eq!(arquivo.metadata().unwrap().permissions().mode() & 0o777, 0o600);
    }
    assert_eq!(std::fs::read_dir(&pasta).unwrap().count(), 1, "sem arquivo provisório");
    std::fs::remove_dir_all(&pasta).unwrap();
    assert!(!format!("{:?}", t.0.root()).contains(&"ab".repeat(8)));
    t.clica("Já guardei o arquivo");
    t.espera("Você disse que já guardou a cópia desta conta.");
}

/// Uma pasta que não é temporária: ali a cópia de segurança é recusada.
fn pasta(nome: &str) -> PathBuf {
    let pasta = PathBuf::from(env!("CARGO_TARGET_TMPDIR")).join(format!("{nome}-{}", std::process::id()));
    std::fs::create_dir_all(&pasta).unwrap();
    pasta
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
        "O computador e pelo menos um navegador confiam",
        "Chrome e parecidos; Firefox. Outro navegador pode mostrar aviso.",
        "A versão 0.1.31 está disponível",
        "Última verificação há 1 hora.",
    ] {
        assert!(t.tem(texto), "{texto}");
    }
    assert!(!t.tem("parado.bl"));
    assert_eq!(certificado(&s), 1);
    t.clica("Copiar");
    t.espera("Copiado");
    t.clica("Instalar em Ajustes");
    t.espera("Abrir sites .bl e .lo neste computador");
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

fn ajustes(s: &Servidor) -> Tela {
    let mut t = Tela::nova(&s.url);
    t.clica("Ajustes");
    t.espera("Certificado nos navegadores");
    while t.tem("Conferindo…") {
        std::thread::sleep(Duration::from_millis(10));
        t.0.step();
    }
    t
}

fn caminhos(s: &Servidor) -> Vec<String> {
    s.mudancas().into_iter().map(|p| p.caminho).collect()
}

#[test]
fn ativa_e_desativa_os_enderecos_da_rede() {
    let s = Servidor::novo();
    s.estado().dns = false;
    let mut t = Tela::nova(&s.url);
    t.clica("Ir para Ajustes");
    t.espera("Desativado: os sites .bl e .lo não abrem aqui");
    assert!(t.tem("pode pedir a senha de administrador"));
    t.clica("Ativar");
    t.espera("Pronto. Se um site .bl ou .lo já estava aberto");
    t.espera("Ativado: o navegador encontra");

    t.clica("Desativar");
    t.espera("deixam de abrir neste computador");
    t.clica("Cancelar");
    assert_eq!(caminhos(&s), ["/api/dns/enable-system"], "só com a confirmação");
    t.clica("Desativar");
    t.clica("Desativar agora");
    t.espera("Os sites .bl e .lo não abrem mais");
    t.espera("Desativado:");
    assert_eq!(caminhos(&s), ["/api/dns/enable-system", "/api/dns/disable-system"]);
}

#[test]
fn ajuste_recusado_explica_o_motivo() {
    let s = Servidor::novo();
    s.estado().dns = false;
    let mut t = ajustes(&s);
    for (codigo, erro, texto) in [
        (
            500,
            "ativar DNS sistema: setcap: exit status 126 ()",
            "A senha de administrador não foi confirmada",
        ),
        (500, "ativar DNS sistema: porta 127.0.0.1:53 ocupada", "Outro programa deste computador já cuida"),
        (500, "ativar DNS sistema: drop-in systemd-resolved: falhou", "não conseguiu concluir"),
    ] {
        s.estado().falhas = vec![("/api/dns/", codigo, json!({ "error": erro }).to_string())];
        t.clica("Ativar");
        t.espera(texto);
        assert!(!t.tem("setcap") && !t.tem("systemd") && !t.tem("Pronto."));
        assert!(t.tem("Desativado:"));
    }
}

#[test]
fn agent_que_some_no_meio_do_ajuste_nao_vira_sucesso_nem_falha() {
    let s = Servidor::novo();
    s.estado().dns = false;
    s.estado().cai_em = Some("/api/dns/enable-system");
    let mut t = ajustes(&s);
    t.clica("Ativar");
    t.espera("parou de responder no meio do pedido");
    // O pedido tinha sido feito: a tela mostra a situação de verdade.
    t.espera("Ativado: o navegador encontra");
}

#[test]
fn instala_o_certificado() {
    let s = Servidor::novo();
    s.estado().confianca = false;
    let mut t = ajustes(&s);
    t.espera("ainda não confia nos certificados");
    s.estado().aviso_navegadores = "certutil não encontrado (instale libnss3-tools)";
    t.clica("Instalar o certificado");
    t.espera("não foi possível instalar em todos os navegadores");
    s.estado().aviso_navegadores = "";
    t.espera("O computador e pelo menos um navegador confiam");
    t.clica("Instalar de novo");
    t.espera("Feche os navegadores e abra de novo");
    assert!(!t.tem("/home/"));
    assert_eq!(caminhos(&s), ["/api/ca/install-trust"; 2]);
}

#[test]
fn inicia_com_o_computador() {
    let s = Servidor::novo();
    let mut t = ajustes(&s);
    t.clica("Iniciar com o computador");
    t.espera("O Agent vai abrir quando você entrar");
    t.espera("O Agent abre sozinho");
    t.clica("Não iniciar sozinho");
    t.espera("O Agent não abre mais sozinho");
    assert_eq!(caminhos(&s), ["/api/autostart/enable", "/api/autostart/disable"]);
}

#[test]
fn o_pacote_que_abre_sozinho_nao_fica_escondido() {
    let s = Servidor::novo();
    let raiz = pasta("inicio");
    let sistema = raiz.join("todos/autostart");
    std::fs::create_dir_all(&sistema).unwrap();
    std::fs::write(sistema.join("buscalogo-agent.desktop"), "[Desktop Entry]\nExec=/x\n").unwrap();
    let pastas = Folders::new([raiz.join("pessoa"), raiz.join("todos")]);
    let mut t = Tela::com(&s.url, |s| s.autostart = Some(pastas));
    t.espera("Tudo funcionando");
    t.clica("Ajustes");
    // O Agent diz que não; o arquivo do pacote diz que sim.
    t.espera("O Agent abre sozinho");
    t.clica("Não iniciar sozinho");
    t.espera("O programa instalado ainda abre sozinho");
    assert!(t.tem("O Agent abre sozinho"));
    assert_eq!(caminhos(&s), ["/api/autostart/disable"]);
    std::fs::remove_dir_all(raiz).unwrap();
}

#[test]
fn para_o_agent_so_com_a_confirmacao() {
    let s = Servidor::novo();
    let mut t = ajustes(&s);
    t.clica("Parar o Agent");
    t.espera("A rede e os seus sites param neste computador");
    t.clica("Cancelar");
    assert!(s.mudancas().is_empty());
    t.clica("Parar o Agent");
    t.clica("Parar agora");
    t.espera("O Agent não está em execução");
    assert_eq!(caminhos(&s), ["/api/shutdown"]);
    s.estado().fora_ate = None;
    t.espera("Fechar esta janela não para o Agent");
    assert!(!t.tem("Parar agora") && !t.tem("continua funcionando. Tente"));
}

#[test]
fn atualiza_e_reencontra_o_agent() {
    let s = Servidor::novo();
    s.estado().atualizacao = true;
    // O Agent sai antes de responder, e volta depois.
    s.estado().cai_em = Some("/api/update/install");
    s.estado().reinicio = Some(Duration::from_millis(1500));
    let mut t = Tela::nova(&s.url);
    t.clica("Ver a atualização");
    t.clica("Instalar atualização");
    t.espera("O computador vai pedir a senha");
    assert!(s.mudancas().is_empty(), "só com a confirmação");
    t.clica("Instalar agora");
    t.espera("Baixando a atualização: 50%");
    t.espera("Ele está reiniciando");
    assert!(!t.tem("O Agent não está em execução"));
    t.espera("Pronto. O BuscaLogo Agent foi atualizado para a versão 0.1.31.");
    t.espera("Você está na versão mais recente");
    assert_eq!(caminhos(&s), ["/api/update/download", "/api/update/install"]);
}

#[test]
fn atualizacao_que_falha_diz_o_que_aconteceu() {
    let novo = || {
        let s = Servidor::novo();
        s.estado().atualizacao = true;
        s
    };
    let instala = |s: &Servidor| {
        let mut t = ajustes(s);
        t.clica("Instalar atualização");
        t.clica("Instalar agora");
        t
    };
    // Baixou um arquivo alterado: nada é instalado.
    let s = novo();
    let corpo = json!({ "error": "sha256 não confere (esperado aa..., obtido bb...)" }).to_string();
    s.estado().falhas = vec![("/api/update/download", 400, corpo)];
    instala(&s).espera("O arquivo baixado está incompleto");
    assert_eq!(caminhos(&s), ["/api/update/download"]);

    // A conexão caiu durante o download.
    let s = novo();
    s.estado().cai_em = Some("/api/update/download");
    instala(&s).espera("Nada foi instalado; tente de novo");
    assert_eq!(caminhos(&s), ["/api/update/download"]);

    // A pessoa fechou o pedido de senha.
    let s = novo();
    let corpo = json!({ "error": "dpkg: exit status 126" }).to_string();
    s.estado().falhas = vec![("/api/update/install", 400, corpo)];
    let mut t = instala(&s);
    t.espera("A senha de administrador não foi confirmada");
    t.espera("Instalar atualização");

    // Instalou, mas o Agent não reiniciou.
    let s = novo();
    s.estado().reinicio = None;
    instala(&s).espera("O Agent continua na versão 0.1.30");

    // Reiniciou e não voltou.
    let s = novo();
    s.estado().reinicio = Some(Duration::from_secs(60));
    let mut t = instala(&s);
    t.espera("Ele está reiniciando");
    t.espera("O Agent não está em execução");
}

#[test]
fn instalacao_manual_abre_a_pagina_da_versao() {
    let s = Servidor::novo();
    (s.estado().atualizacao, s.estado().instalavel) = (true, false);
    let mut t = ajustes(&s);
    assert!(!t.tem("Instalar atualização"));
    t.0.get_by_role_and_label(egui::accesskit::Role::Button, "Abrir a página da versão").click();
    t.0.step();
    assert_eq!(t.navegador().as_deref(), Some("https://github.com/exemplo/buscalogo/releases/tag/v0.1.31"));
    assert!(s.mudancas().is_empty());
}

#[test]
fn site_so_esta_no_ar_com_o_https_funcionando() {
    let s = Servidor::novo();
    let programa = TcpListener::bind("127.0.0.1:0").unwrap();
    let destino = format!("http://{}", programa.local_addr().unwrap());
    s.estado().dominios.push(dominio("loja.bl", &[]));
    s.estado().sites =
        vec![json!({ "host": "loja.bl", "type": "proxy", "upstream": destino, "enabled": true })];
    s.estado().certificado = vec!["loja.bl".into()];
    let mut t = Tela::nova(&s.url);
    t.clica("Meus domínios");
    t.espera("No ar");
    // Sem clicar em nada: o HTTPS parou, e depois voltou em outra porta.
    s.estado().https = false;
    t.espera("Fora do ar");
    assert!(!t.tem("No ar"));
    (s.estado().https, s.estado().porta_https) = (true, 8443);
    t.clica("Configurar");
    t.espera("Outro programa deste computador ocupa a porta dos sites");
    s.estado().porta_https = 443;
    t.espera("No ar");
}

/// O BuscaLogo DNS responde na mesma porta que o Agent.
#[test]
fn buscalogo_dns_mostra_so_rede_e_dns() {
    let s = Servidor::novo();
    s.estado().cliente_leve = true;
    let mut t = Tela::nova(&s.url);
    t.espera("Tudo funcionando");
    for texto in [
        "Este computador usa o BuscaLogo DNS",
        "6 vizinhos na rede",
        "0.1.30",
        "O BuscaLogo DNS se atualiza sozinho",
    ] {
        assert!(t.tem(texto), "{texto}");
    }
    for texto in
        ["Meus domínios", "Minha conta", "Sua conta", "Criar minha conta", "Entrar", "Agent continua"]
    {
        assert!(!t.tem(texto), "{texto}");
    }
    // Os atalhos seguem a barra, sem as telas que não existem aqui.
    let atalho = |t: &mut Tela, tecla| {
        t.0.key_press_modifiers(egui::Modifiers::CTRL, tecla);
        t.0.step();
        t.0.step();
    };
    atalho(&mut t, egui::Key::Num4);
    assert!(t.tem("Tudo funcionando"));
    atalho(&mut t, egui::Key::Num2);
    t.espera("BuscaLogo DNS 0.1.30");
    assert!(t.tem("Endereço deste computador") && !t.tem("site publicado") && !t.tem("Nenhum site ligado"));
    atalho(&mut t, egui::Key::Num3);
    t.espera("Abrir sites .bl e .lo");
    assert!(!t.tem("Iniciar com o computador") && !t.tem("Parar o Agent") && !t.tem("BuscaLogo Agent"));

    // Nada do que ele recusa foi pedido.
    let pedidos: Vec<String> = s.estado().pedidos.iter().map(|p| p.caminho.clone()).collect();
    let recusadas = ["/api/update/", "/api/sites", "/api/couchdb/", "/api/account/export"];
    assert!(!pedidos.iter().any(|p| recusadas.iter().any(|r| p.starts_with(r))), "{pedidos:?}");
    assert!(s.mudancas().is_empty());
}

#[test]
fn buscalogo_dns_ainda_deixa_ligar_o_dns() {
    let s = Servidor::novo();
    s.estado().cliente_leve = true;
    s.estado().dns = false;
    s.estado().autoatualiza = Some(false);
    let mut t = Tela::nova(&s.url);
    t.espera("Falta um ajuste");
    assert!(t.tem("A atualização automática está desligada"));
    t.clica("Ir para Ajustes");
    t.clica("Ativar");
    t.espera("Pronto. Se um site .bl");
    assert_eq!(caminhos(&s), ["/api/dns/enable-system"]);
}

/// A pessoa trocou o Agent pelo BuscaLogo DNS com a janela aberta, e ele parou.
#[test]
fn agent_vira_buscalogo_dns_e_sai_do_ar() {
    let s = Servidor::novo();
    let mut t = Tela::nova(&s.url);
    t.espera("Tudo funcionando");
    t.clica("Minha conta");
    t.espera("ana");
    s.estado().cliente_leve = true;
    t.espera("Este computador usa o BuscaLogo DNS");
    s.estado().fora_ate = Some(Instant::now() + Duration::from_secs(1));
    t.espera("O BuscaLogo DNS não");
    assert!(!t.tem("Abrir o Agent"));
    t.espera("Tudo funcionando");
}

/// Visto em um Agent 0.1.34 de verdade, no Windows.
#[test]
fn no_windows_nao_fala_de_senha_e_confia_no_sistema() {
    let s = Servidor::novo();
    s.estado().sistema = "windows";
    s.estado().dns = false;
    s.estado().navegadores.clear();
    let t = ajustes(&s);
    assert!(t.tem("Desativado:") && !t.tem("senha de administrador"));
    assert!(t.tem("O computador confia") && t.tem("Edge e Chrome usam a confiança do Windows"));
    assert!(t.tem("Instalar de novo") && t.tem("é um serviço"));
}

#[test]
fn site_de_fabrica_nao_vira_aviso() {
    let s = Servidor::novo();
    s.estado().sites =
        vec![json!({ "host": "buscalogo.bl", "type": "static", "root": "/x", "enabled": true })];
    let mut t = Tela::nova(&s.url);
    t.clica("Situação");
    t.espera("Nenhum site ligado neste computador");
    assert!(!t.tem("Sem certificado"));
}

#[test]
fn aviso_de_sucesso_some_se_a_chave_se_perder() {
    let s = Servidor::novo();
    s.estado().conta = false;
    s.estado().cadastro = None;
    let mut t = Tela::nova(&s.url);
    t.clica("Minha conta");
    t.espera("Criar conta");
    t.escreve("Nome de usuário", "bia");
    t.escreve("Senha nova", "senha-da-bia");
    t.escreve("Repita a senha", "senha-da-bia");
    t.clica("Criar conta");
    t.espera("Conta criada.");
    (s.estado().conta, s.estado().chave) = (false, Some("danificada"));
    t.espera("A chave da sua conta está danificada");
    assert!(!t.tem("Conta criada."));
}

/// Logo depois de ligar, o banco de dados do Agent ainda não abriu e ele
/// responde que não há conta.
#[test]
fn conta_ainda_nao_lida_nunca_oferece_criar_outra() {
    // Primeiro como na 0.1.34, que diz não haver conta; depois como na 0.1.35.
    for sabe_que_nao_sabe in [false, true] {
        conta_que_demora(sabe_que_nao_sabe);
    }
}

#[test]
fn banco_que_nao_abre_tem_duas_saidas_e_nenhuma_cria_conta() {
    let s = Servidor::novo();
    {
        let mut e = s.estado();
        (e.sabe_que_nao_sabe, e.conta, e.banco) = (true, false, false);
        let ocupado = r#"{"error":"o banco de dados já está sendo reparado; aguarde um pouco"}"#;
        e.falhas = vec![("/api/couchdb/repair", 409, ocupado.into())];
    }
    let mut t = Tela::com(&s.url, |s| s.account_patience = Duration::from_millis(1500));
    t.clica("Minha conta");
    t.espera("Tentando de novo…");
    assert!(!t.tem("Reparar"), "ainda é o tempo de uma partida normal");
    t.clica("Reparar banco de dados");
    t.espera("O Agent já está reparando");
    for (codigo, corpo, frase) in [
        (
            401,
            r#"{"error":"unauthorized: configure api.token ou faça login"}"#,
            "não aceitou o pedido desta janela",
        ),
        (403, "Forbidden\n", "O reparo não funcionou."),
        (
            500,
            r#"{"error":"CouchDB iniciou mas não respondeu em http://127.0.0.1:5984"}"#,
            "O reparo não funcionou.",
        ),
    ] {
        s.estado().falhas[0] = ("/api/couchdb/repair", codigo, corpo.into());
        t.clica("Reparar banco de dados");
        t.espera(frase);
    }
    assert!(!t.tem("Criar") && !t.tem("Entrar") && !t.tem("127.0.0.1:5984"));

    // Recuperar sem o banco pede a confirmação de quem pode ter outra conta.
    t.clica("Usar a cópia de segurança");
    t.espera("Recuperar a conta");
    t.clica("← Voltar");
    s.estado().falhas.clear();
    t.clica("Reparar banco de dados");
    t.espera("Entrar na conta");
    assert!(!t.tem("Reparar"));
}

fn conta_que_demora(sabe_que_nao_sabe: bool) {
    let s = Servidor::novo();
    s.estado().sabe_que_nao_sabe = sabe_que_nao_sabe;
    s.estado().conta = false;
    s.estado().banco = false;
    let mut t = Tela::nova(&s.url);
    t.espera("Não foi possível consultar a conta");
    assert!(!t.tem("Criar minha conta") && !t.tem("Nenhuma conta"));
    t.clica("Minha conta");
    t.espera("não quer dizer que a conta foi apagada");
    assert!(!t.tem("Criar conta") && !t.tem("Entrar"));
    t.clica("Meus domínios");
    t.espera("Não foi possível consultar a conta");
    s.estado().banco = true;
    t.espera("Entre na sua conta");
    t.clica("Minha conta");
    t.espera("Entrar na conta");
}

#[test]
fn quem_precisa_entrar_ve_a_entrada_e_nao_o_cadastro() {
    let s = Servidor::novo();
    s.estado().estranho = true;
    let mut t = Tela::nova(&s.url);
    t.espera("Entrar na conta");
    assert!(!t.tem("Criar minha conta"));
    t.clica("Minha conta");
    t.espera("Senha");
    assert!(t.tem("Entrar") && !t.tem("Criar conta") && !t.tem("Repita a senha"));
}

/// Visto em um Agent de verdade sem internet.
#[test]
fn verificacao_que_falhou_nao_vira_versao_mais_recente() {
    let s = Servidor::novo();
    s.estado().sem_verificar = true;
    let mut t = Tela::nova(&s.url);
    t.espera("Ainda não procurou uma versão nova");
    assert!(!t.tem("Você está na versão mais recente"));
    s.estado().andamento = "error";
    let mut t = Tela::nova(&s.url);
    t.espera("A última verificação de atualizações falhou");
    assert!(!t.tem("Você está na versão mais recente"));
}

/// Na 0.1.35, `sem_cadastro` vem com `setup_required: false`; para quem o Agent
/// não reconhece, nem a `chave` vem.
#[test]
fn chave_sem_cadastro_nao_depende_de_setup_required() {
    for (novo, estranho) in [(false, false), (true, false), (true, true)] {
        let s = Servidor::novo();
        {
            let mut e = s.estado();
            (e.conta, e.cadastro, e.chave) = (false, None, Some("sem_cadastro"));
            (e.sabe_que_nao_sabe, e.estranho) = (novo, estranho);
        }
        let mut t = Tela::nova(&s.url);
        t.clica("Minha conta");
        t.espera("Há uma chave sem conta neste computador");
        assert!(!t.tem("Criar minha conta"));
    }
}
