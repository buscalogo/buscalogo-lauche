//! No Windows, o instalador pede que os programas abertos fechem para trocar os
//! arquivos deles, e abre de novo os que se registraram. O fim da sessão da
//! pessoa chega do mesmo jeito.

use fastframe_shell::Waker;

#[cfg(windows)]
use fastframe_power::{Ack, Event, Power};

/// Vazia fora do Windows e nos testes.
#[derive(Default)]
pub struct Session {
    #[cfg(windows)]
    inner: Option<Inner>,
}

#[cfg(windows)]
struct Inner {
    power: Power,
    base: String,
    /// O sistema espera por esta resposta.
    ending: Option<Ack>,
    hidden: Option<bool>,
}

impl Session {
    pub fn new(base: &str, waker: &Waker) -> Self {
        #[cfg(windows)]
        {
            let waker = waker.clone();
            let power = Power::spawn(move || waker.wake());
            Self { inner: Some(Inner { power, base: base.to_owned(), ending: None, hidden: None }) }
        }
        #[cfg(not(windows))]
        {
            let _ = (base, waker);
            Self::default()
        }
    }

    /// O sistema pediu para o app fechar. Também registra como o instalador
    /// deve abri-lo de novo: com a janela ou só com o ícone.
    pub fn ending(&mut self, hidden: bool) -> bool {
        #[cfg(windows)]
        if let Some(inner) = &mut self.inner {
            if inner.hidden.replace(hidden) != Some(hidden) {
                register(&inner.base, hidden);
            }
            for event in inner.power.events() {
                match event {
                    Event::EndingSession(ack) => inner.ending = Some(ack),
                    Event::Suspending(ack) => ack.done(),
                    _ => {}
                }
            }
            return inner.ending.is_some();
        }
        let _ = hidden;
        false
    }

    /// Tudo foi salvo: o sistema pode seguir.
    pub fn done(&mut self) {
        #[cfg(windows)]
        if let Some(ack) = self.inner.as_mut().and_then(|i| i.ending.take()) {
            ack.done();
        }
    }
}

#[cfg(windows)]
fn register(base: &str, hidden: bool) {
    use windows_sys::Win32::System::Recovery::{
        RESTART_NO_CRASH, RESTART_NO_HANG, RESTART_NO_REBOOT, RegisterApplicationRestart,
    };

    use crate::relaunch::{RESUME, Resume};
    let resume = Resume { hidden, ours: false };
    let line = format!("--api {base} {RESUME} {}", resume.argument());
    let line: Vec<u16> = line.encode_utf16().chain([0]).collect();
    // SAFETY: texto UTF-16 terminado em zero, vivo durante a chamada.
    let code = unsafe {
        RegisterApplicationRestart(line.as_ptr(), RESTART_NO_CRASH | RESTART_NO_HANG | RESTART_NO_REBOOT)
    };
    if code != 0 {
        eprintln!("RegisterApplicationRestart: {code:#x}");
    }
}
