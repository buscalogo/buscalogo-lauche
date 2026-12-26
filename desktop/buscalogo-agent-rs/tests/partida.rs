//! O `launch.sh` do pacote `.deb`: a janela que não abre não deixa o Agent parado.
#![cfg(target_os = "linux")]

use std::net::TcpListener;
use std::os::unix::fs::PermissionsExt;
use std::path::PathBuf;
use std::process::Command;

use buscalogo_agent_ui::opening::{OPENING_ENV, finished, started};

struct Instalado(PathBuf);

impl Instalado {
    /// Uma cópia da pasta do programa, com a janela, o Agent e o aviso de mentira.
    fn novo(nome: &str, janela: &str, porta: u16) -> Self {
        let pasta = std::env::temp_dir().join(format!("bl-partida-{nome}-{}", std::process::id()));
        let _ = std::fs::remove_dir_all(&pasta);
        std::fs::create_dir_all(pasta.join("bin")).unwrap();
        std::fs::create_dir_all(pasta.join("sessao")).unwrap();
        let i = Self(pasta);
        let original = concat!(env!("CARGO_MANIFEST_DIR"), "/../../dist/buscalogo-agent-launch.sh");
        let texto = std::fs::read_to_string(original).unwrap();
        assert!(texto.contains("\nPORTA=9970\n") && texto.contains("\nespera=60\n"));
        let texto = texto.replace("PORTA=9970", &format!("PORTA={porta}")).replace("espera=60", "espera=2");
        i.programa("launch.sh", &texto);
        i.programa("buscalogo-agent", &format!("#!/bin/sh\necho \"$@\" > janela\n{janela}\n"));
        i.programa("buscalogo-agentd", "#!/bin/sh\necho \"$@\" >> agent\n");
        i.programa("bin/zenity", &format!("#!/bin/sh\necho \"$@\" > '{}'\n", i.0.join("aviso").display()));
        i.programa("bin/xdg-open", &format!("#!/bin/sh\necho \"$@\" > '{}'\n", i.0.join("abriu").display()));
        i
    }

    fn programa(&self, nome: &str, texto: &str) {
        let caminho = self.0.join(nome);
        std::fs::write(&caminho, texto).unwrap();
        std::fs::set_permissions(caminho, std::fs::Permissions::from_mode(0o755)).unwrap();
    }

    fn abre(&self) -> Option<i32> {
        // Pelo atalho, como em /usr/local/bin.
        let atalho = self.0.join("bin/buscalogo-agent");
        std::os::unix::fs::symlink(self.0.join("launch.sh"), &atalho).unwrap();
        let path = format!("{}:/usr/bin:/bin", self.0.join("bin").display());
        Command::new(atalho)
            .arg("--um")
            .env("PATH", path)
            .env("XDG_RUNTIME_DIR", self.0.join("sessao"))
            .current_dir(&self.0)
            .status()
            .unwrap()
            .code()
    }

    fn le(&self, arquivo: &str) -> String {
        std::fs::read_to_string(self.0.join(arquivo)).unwrap_or_default()
    }
}

impl Drop for Instalado {
    fn drop(&mut self) {
        let _ = std::fs::remove_dir_all(&self.0);
    }
}

#[test]
fn janela_que_fecha_normalmente_nao_abre_nada() {
    let ouvinte = TcpListener::bind("127.0.0.1:0").unwrap();
    for (fim, codigo) in [("exit 0", 0), ("exit 2", 2), ("kill -TERM $$", 143), ("kill -KILL $$", 137)] {
        let i = Instalado::novo("normal", fim, ouvinte.local_addr().unwrap().port());
        assert_eq!(i.abre(), Some(codigo), "{fim}");
        assert_eq!((i.le("janela").as_str(), i.le("agent"), i.le("aviso")), ("--um\n", "".into(), "".into()));
    }
}

#[test]
fn janela_que_nao_abre_deixa_o_agent_e_o_aviso() {
    let ouvinte = TcpListener::bind("127.0.0.1:0").unwrap();
    let porta = ouvinte.local_addr().unwrap().port();
    // O erro do OpenGL, o do Rust e o do driver que derruba o programa.
    for (fim, codigo) in [("exit 1", 1), ("exit 101", 101), ("kill -SEGV $$", 139)] {
        let i = Instalado::novo("falha", fim, porta);
        assert_eq!(i.abre(), Some(codigo), "{fim}");
        assert_eq!(i.le("agent"), "--no-tray\n");
        assert!(i.le("aviso").contains("O Agent está funcionando sem ela"), "{}", i.le("aviso"));
        assert_eq!(i.le("abriu"), format!("http://127.0.0.1:{porta}\n"), "aceitou abrir o painel");
        assert_eq!(std::fs::read_dir(i.0.join("sessao")).unwrap().count(), 0, "não deixa arquivos");
    }
}

/// No fim da sessão a tela some com a janela aberta.
#[test]
fn janela_que_abriu_e_morreu_depois_nao_traz_o_agent_de_volta() {
    let livre = TcpListener::bind("127.0.0.1:0").unwrap().local_addr().unwrap().port();
    for (fim, codigo) in [("exit 1", 1), ("exit 101", 101), ("kill -SEGV $$", 139)] {
        let i = Instalado::novo("sessao", &format!("rm \"${OPENING_ENV}\"\n{fim}"), livre);
        assert_eq!(i.abre(), Some(codigo), "{fim}");
        assert_eq!((i.le("agent"), i.le("aviso")), (String::new(), String::new()), "{fim}");
        assert_eq!(std::fs::read_dir(i.0.join("sessao")).unwrap().count(), 0, "não deixa arquivos");
    }
}

/// O lado da janela no mesmo combinado.
#[test]
fn a_janela_marca_que_esta_abrindo_e_que_abriu() {
    let marca = std::env::temp_dir().join(format!("bl-abrindo-{}", std::process::id()));
    // SAFETY: nenhum outro teste deste arquivo lê esta variável neste processo.
    unsafe { std::env::set_var(OPENING_ENV, &marca) };
    for _ in 0..2 {
        started();
        assert!(marca.exists());
        finished();
        assert!(!marca.exists());
    }
    std::fs::write(&marca, "").unwrap();
    finished();
    assert!(marca.exists(), "só a primeira chamada depois de abrir mexe no arquivo");
    std::fs::remove_file(marca).unwrap();
}

#[test]
fn aviso_que_nao_abre_passa_para_o_seguinte() {
    let ouvinte = TcpListener::bind("127.0.0.1:0").unwrap();
    let i = Instalado::novo("aviso", "exit 1", ouvinte.local_addr().unwrap().port());
    // Sem tela, o zenity sai com 1, o mesmo código de quem o fecha se ninguém pedir outro.
    i.programa("bin/zenity", "#!/bin/sh\n[ $ZENITY_CANCEL$ZENITY_ESC = 1010 ] && exit 1\n");
    i.programa(
        "bin/kdialog",
        &format!("#!/bin/sh\necho \"$@\" > '{}'\nexit 1\n", i.0.join("aviso").display()),
    );
    assert_eq!(i.abre(), Some(1));
    assert!(i.le("aviso").contains("O Agent está funcionando sem ela"), "{}", i.le("aviso"));
    assert!(i.le("abriu").is_empty(), "a pessoa só fechou o aviso");
}

#[test]
fn fechar_o_zenity_encerra_o_aviso() {
    let ouvinte = TcpListener::bind("127.0.0.1:0").unwrap();
    let i = Instalado::novo("fecha", "exit 1", ouvinte.local_addr().unwrap().port());
    i.programa("bin/zenity", "#!/bin/sh\nexit $ZENITY_ESC\n");
    i.programa("bin/kdialog", &format!("#!/bin/sh\necho \"$@\" > '{}'\n", i.0.join("aviso").display()));
    assert_eq!(i.abre(), Some(1));
    assert_eq!((i.le("aviso"), i.le("abriu")), (String::new(), String::new()));
}

#[test]
fn nao_diz_que_funciona_quando_nem_o_agent_abriu() {
    let livre = TcpListener::bind("127.0.0.1:0").unwrap().local_addr().unwrap().port();
    let i = Instalado::novo("nada", "exit 1", livre);
    assert_eq!(i.abre(), Some(1));
    assert_eq!(i.le("agent"), "--no-tray\n");
    assert!(i.le("aviso").contains("O BuscaLogo Agent não abriu"), "{}", i.le("aviso"));
    assert!(i.le("abriu").is_empty());
}
