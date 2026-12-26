//! Abrir e encerrar o Agent, como a janela Neutralino faz.
//!
//! No Linux o Agent é um programa ao lado da janela: se ninguém atende na API,
//! ela o abre. No Windows instalado ele é um serviço, que só um administrador
//! inicia. A janela só encerra o Agent que ela mesma abriu.

use std::path::{Path, PathBuf};
use std::process::{Child, Command, Stdio};
use std::sync::{Mutex, MutexGuard, PoisonError};
use std::time::{Duration, Instant};

use crate::api::{ApiError, Client};
use crate::identity::DEFAULT_API;

const PROGRAM: &str = if cfg!(windows) { "buscalogo-agentd.exe" } else { "buscalogo-agentd" };
#[cfg(unix)]
const INSTALLED: &str = "/opt/buscalogo";
/// Quanto esperar ele atender: a partida leva vários segundos.
const PATIENCE: Duration = Duration::from_secs(60);
/// O Agent leva uns dois segundos para encerrar, e desiste sozinho em oito.
const GOODBYE: Duration = Duration::from_secs(10);

/// Como abrir o Agent neste computador.
#[derive(Clone, Debug, PartialEq, Eq)]
pub enum Kind {
    Program(PathBuf),
    /// O serviço do Windows. Só quando a pessoa pede.
    Service,
}

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum Started {
    /// Aberto por esta janela.
    Ours,
    /// Já havia um, ou é o serviço do Windows.
    Attached,
}

#[derive(Default)]
struct Running {
    child: Option<Child>,
    /// Uma atualização vai trocar o processo por outro, que continua nosso.
    replaced: bool,
    /// A versão que era nossa quando a espera pela troca acabou. Se outra
    /// aparecer, a troca aconteceu depois disso.
    late: Option<String>,
}

#[derive(Default)]
pub struct Daemon {
    kind: Option<Kind>,
    running: Mutex<Running>,
}

impl Daemon {
    /// Procura o Agent. Com outro endereço da API, só vale o programa ao lado
    /// da janela: o instalado atenderia no endereço padrão.
    pub fn find(base: &str) -> Self {
        let here = std::env::current_exe().ok();
        let beside = here.as_deref().and_then(Path::parent);
        Self::with(find(beside, base == DEFAULT_API))
    }

    pub fn with(kind: Option<Kind>) -> Self {
        Self { kind, running: Mutex::default() }
    }

    pub fn kind(&self) -> Option<&Kind> {
        self.kind.as_ref()
    }

    fn lock(&self) -> MutexGuard<'_, Running> {
        self.running.lock().unwrap_or_else(PoisonError::into_inner)
    }

    /// O Agent em execução foi aberto por esta janela?
    pub fn ours(&self) -> bool {
        let mut r = self.lock();
        if r.child.as_mut().is_some_and(|c| !matches!(c.try_wait(), Ok(None))) {
            r.child = None;
        }
        r.child.is_some() || r.replaced
    }

    /// O Agent vai reiniciar em outro processo.
    pub fn will_be_replaced(&self) {
        let ours = self.ours();
        self.lock().replaced = ours;
    }

    /// A troca do Agent de versão `current` falhou, ou demorou demais: ele
    /// ainda pode voltar mais tarde.
    pub fn not_replaced(&self, current: &str) {
        let mut r = self.lock();
        if std::mem::take(&mut r.replaced) {
            r.late = Some(current.to_owned());
        }
    }

    /// O Agent respondeu, nesta versão. `true` se é o sucessor que atrasou.
    pub fn seen(&self, version: &str) -> bool {
        let mut r = self.lock();
        let arrived = r.late.as_deref().is_some_and(|late| late != version);
        if arrived {
            (r.late, r.replaced) = (None, true);
        }
        arrived
    }

    /// O Agent em execução foi aberto pela janela que esta substituiu.
    pub fn adopt(&self) {
        self.lock().replaced = true;
    }

    /// Abre o Agent e espera ele atender. Demora: roda fora da interface.
    pub fn start(&self, client: &Client) -> Result<Started, String> {
        // Qualquer resposta, mesmo um erro, é de alguém que já está lá.
        if client.status() != Err(ApiError::Offline) {
            return Ok(Started::Attached);
        }
        match &self.kind {
            None => Err("O BuscaLogo Agent não foi encontrado neste computador. Instale-o de novo.".into()),
            Some(Kind::Program(path)) => self.start_program(path, client),
            #[cfg(windows)]
            Some(Kind::Service) => {
                service::start()?;
                if answers(client, PATIENCE, || false) {
                    Ok(Started::Attached)
                } else {
                    Err("O serviço do Agent foi iniciado, mas ainda não respondeu. Espere mais um pouco."
                        .into())
                }
            }
            #[cfg(not(windows))]
            Some(Kind::Service) => Err("Só há serviço no Windows.".into()),
        }
    }

    fn start_program(&self, path: &Path, client: &Client) -> Result<Started, String> {
        if !self.ours() {
            let mut command = Command::new(path);
            command.arg("--no-tray").stdin(Stdio::null()).stdout(Stdio::null()).stderr(Stdio::null());
            if let Some(folder) = path.parent() {
                command.current_dir(folder);
            }
            #[cfg(windows)]
            hide_console(&mut command);
            let child = command.spawn().map_err(|e| {
                eprintln!("{}: {e}", path.display());
                "Não foi possível abrir o BuscaLogo Agent. Instale-o de novo.".to_owned()
            })?;
            *self.lock() = Running { child: Some(child), ..Default::default() };
        }
        if answers(client, PATIENCE, || !self.ours()) {
            return Ok(if self.ours() { Started::Ours } else { Started::Attached });
        }
        // Uma segunda cópia se recusa a abrir e sai: quem atende é a primeira,
        // que pode ainda estar começando.
        if !self.ours() {
            if answers(client, Duration::from_secs(5), || false) {
                return Ok(Started::Attached);
            }
            return Err("O Agent abriu e fechou em seguida. Espere um minuto e tente de novo. Se \
                        continuar, reinicie o computador."
                .into());
        }
        Err("O Agent foi aberto, mas ainda não respondeu. Espere mais um pouco: esta tela se atualiza \
             sozinha."
            .into())
    }

    /// Encerra o Agent, se foi esta janela que o abriu. Espera ele terminar.
    pub fn stop(&self, client: &Client) {
        if !self.ours() {
            return;
        }
        let Running { child, replaced, .. } = std::mem::take(&mut *self.lock());
        let Some(mut child) = child else {
            // O sucessor, depois de uma atualização: não é processo nosso.
            let _ = client.shut_down();
            return;
        };
        #[cfg(unix)]
        let _ = rustix::process::kill_process(
            rustix::process::Pid::from_child(&child),
            rustix::process::Signal::TERM,
        );
        #[cfg(not(unix))]
        let _ = client.shut_down();
        let started = Instant::now();
        while matches!(child.try_wait(), Ok(None)) {
            if started.elapsed() > GOODBYE {
                let _ = child.kill();
                let _ = child.wait();
                break;
            }
            std::thread::sleep(Duration::from_millis(50));
        }
        if replaced {
            // No meio da troca, o sucessor pode já ter chegado.
            let _ = client.shut_down();
        }
    }

    /// Para o Agent porque a pessoa pediu, seja quem for que o abriu. Devolve
    /// se ele parou mesmo.
    pub fn halt(&self, client: &Client) -> Result<bool, ApiError> {
        if self.ours() {
            self.stop(client);
        } else {
            match client.shut_down() {
                // Ele pode sair antes de responder.
                Ok(()) | Err(ApiError::Offline | ApiError::Timeout) => {}
                Err(e) => return Err(e),
            }
        }
        let started = Instant::now();
        while started.elapsed() < GOODBYE {
            if client.status() == Err(ApiError::Offline) {
                return Ok(true);
            }
            std::thread::sleep(Duration::from_millis(300));
        }
        Ok(false)
    }
}

/// Espera o Agent atender, ou `give_up`.
fn answers(client: &Client, patience: Duration, give_up: impl Fn() -> bool) -> bool {
    let started = Instant::now();
    while started.elapsed() < patience {
        if client.status().is_ok() {
            return true;
        }
        if give_up() {
            return false;
        }
        std::thread::sleep(Duration::from_millis(300));
    }
    false
}

/// As mesmas pastas da janela Neutralino, na mesma ordem.
fn find(beside: Option<&Path>, installed: bool) -> Option<Kind> {
    #[cfg(windows)]
    if installed && service::installed() {
        return Some(Kind::Service);
    }
    let mut folders: Vec<PathBuf> = Vec::new();
    if let Some(beside) = beside {
        folders.push(beside.to_owned());
        folders.extend(beside.parent().map(Path::to_owned));
    }
    #[cfg(unix)]
    if installed {
        folders.push(INSTALLED.into());
    }
    #[cfg(not(unix))]
    let _ = installed;
    folders.into_iter().map(|f| f.join(PROGRAM)).find(|p| runnable(p)).map(Kind::Program)
}

fn runnable(path: &Path) -> bool {
    let Ok(info) = path.metadata() else { return false };
    #[cfg(unix)]
    let allowed = std::os::unix::fs::PermissionsExt::mode(&info.permissions()) & 0o111 != 0;
    #[cfg(not(unix))]
    let allowed = true;
    info.is_file() && allowed
}

#[cfg(windows)]
fn hide_console(command: &mut Command) {
    use std::os::windows::process::CommandExt;
    const CREATE_NO_WINDOW: u32 = 0x0800_0000;
    command.creation_flags(CREATE_NO_WINDOW);
}

#[cfg(windows)]
mod service {
    use std::process::Command;

    use windows_sys::Win32::UI::Shell::ShellExecuteW;
    use windows_sys::Win32::UI::WindowsAndMessaging::SW_HIDE;

    const NAME: &str = "BuscaLogoAgent";
    const DENIED: i32 = 5;
    const ALREADY_RUNNING: i32 = 1056;
    const DISABLED: i32 = 1058;

    /// O `sc` sai com o código de erro do Windows, igual em qualquer idioma.
    fn sc(action: &str) -> i32 {
        let mut command = Command::new(program());
        command.args([action, NAME]);
        super::hide_console(&mut command);
        command.output().ok().and_then(|o| o.status.code()).unwrap_or(-1)
    }

    fn program() -> String {
        let windows = std::env::var("SystemRoot").unwrap_or_else(|_| r"C:\Windows".into());
        format!(r"{windows}\System32\sc.exe")
    }

    pub fn installed() -> bool {
        sc("query") == 0
    }

    pub fn start() -> Result<(), String> {
        match sc("start") {
            0 | ALREADY_RUNNING => Ok(()),
            DENIED if elevated() && running_soon() => Ok(()),
            DENIED => Err("Só um administrador deste computador pode iniciar o Agent, e a permissão \
                           não foi dada. Tente de novo e escolha Sim, ou reinicie o computador."
                .into()),
            DISABLED => {
                Err("O serviço do BuscaLogo Agent está desativado no Windows. Instale o Agent de novo."
                    .into())
            }
            code => {
                eprintln!("sc start: {code}");
                Err("O Windows não conseguiu iniciar o Agent. Reinicie o computador.".into())
            }
        }
    }

    /// O comando com permissão roda à parte: quem diz se deu certo é o serviço.
    fn running_soon() -> bool {
        (0..40).any(|_| {
            std::thread::sleep(std::time::Duration::from_millis(500));
            let mut command = Command::new(program());
            command.args(["query", NAME]);
            super::hide_console(&mut command);
            // Estes nomes não são traduzidos.
            command.output().is_ok_and(|o| {
                let text = String::from_utf8_lossy(&o.stdout);
                text.contains("RUNNING") || text.contains("START_PENDING")
            })
        })
    }

    /// Pede a permissão de administrador do Windows. `false` se a pessoa negar.
    fn elevated() -> bool {
        let wide = |s: &str| s.encode_utf16().chain([0]).collect::<Vec<u16>>();
        let (verb, file, args) = (wide("runas"), wide(&program()), wide(&format!("start {NAME}")));
        // Textos terminados em zero, vivos durante a chamada.
        let result = unsafe {
            ShellExecuteW(
                std::ptr::null_mut(),
                verb.as_ptr(),
                file.as_ptr(),
                args.as_ptr(),
                std::ptr::null(),
                SW_HIDE,
            )
        };
        result as usize > 32
    }
}

#[cfg(all(test, unix))]
mod tests {
    use super::*;
    use std::os::unix::fs::PermissionsExt;

    #[test]
    fn acha_o_programa_ao_lado_ou_na_pasta_de_cima() {
        let root = std::env::temp_dir().join(format!("bl-acha-{}", std::process::id()));
        let inner = root.join("janela");
        std::fs::create_dir_all(&inner).unwrap();
        let put = |folder: &Path, mode| {
            let path = folder.join(PROGRAM);
            std::fs::write(&path, "").unwrap();
            std::fs::set_permissions(&path, std::fs::Permissions::from_mode(mode)).unwrap();
            path
        };
        assert_eq!(find(Some(&inner), false), None);
        put(&inner, 0o644);
        assert_eq!(find(Some(&inner), false), None, "sem permissão de execução");
        let above = put(&root, 0o755);
        assert_eq!(find(Some(&inner), false), Some(Kind::Program(above)));
        let beside = put(&inner, 0o755);
        assert_eq!(find(Some(&inner), false), Some(Kind::Program(beside)));
        std::fs::remove_dir_all(root).unwrap();
    }
}
