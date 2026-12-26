// No Windows, abrir o app não deve mostrar um terminal.
#![cfg_attr(windows, windows_subsystem = "windows")]

use std::process::ExitCode;
use std::sync::Arc;
use std::sync::mpsc::channel;

use buscalogo_agent_ui::api::{Client, normalize_base};
use buscalogo_agent_ui::autostart::Folders;
use buscalogo_agent_ui::daemon::Daemon;
use buscalogo_agent_ui::identity::{API_ENV, APP_ID, DEFAULT_API, VERSION};
use buscalogo_agent_ui::relaunch::{RESUME, Relaunch, Resume};
use buscalogo_agent_ui::service::{Event, Service};
use buscalogo_agent_ui::session::Session;
use buscalogo_agent_ui::{config, desktop, memory, render, ui};
use fastframe_instance::{Claim, Slot};
use fastframe_shell::{Shell, Waker};

const HELP: &str = "Uso: buscalogo-agent-ui [--api ENDEREÇO]

  --api ENDEREÇO  endereço do Agent (padrão: http://127.0.0.1:9970);
                  também pode vir em BUSCALOGO_AGENT_API
  --ajuda         mostra esta ajuda";

fn main() -> ExitCode {
    memory::setup();
    // Antes de tudo: uma atualização pode trocar o arquivo a qualquer momento.
    let relaunch = Relaunch::here().map(Arc::new);
    let mut resume = None;
    let mut api = std::env::var(API_ENV).ok().filter(|v| !v.trim().is_empty());
    let mut args = std::env::args().skip(1);
    while let Some(arg) = args.next() {
        match (arg.as_str(), args.next()) {
            ("--api", Some(address)) => api = Some(address),
            // Só a própria janela usa, ao virar o programa novo.
            (RESUME, Some(how)) => resume = Resume::parse(&how),
            ("--ajuda" | "--help" | "-h", _) => {
                println!("{HELP}");
                return ExitCode::SUCCESS;
            }
            _ => {
                eprintln!("{HELP}");
                return ExitCode::from(2);
            }
        }
    }
    let base = match normalize_base(api.as_deref().unwrap_or(DEFAULT_API)) {
        Ok(base) => base,
        Err(e) => {
            eprintln!("{e}");
            return ExitCode::from(2);
        }
    };
    let result = run(&base, resume, relaunch.clone());
    let result = match relaunch.and_then(|r| Some((r.take()?, r))) {
        Some((resume, relaunch)) if result.is_ok() => match relaunch.run(&base, resume) {
            Ok(()) => return ExitCode::SUCCESS,
            // Se o programa novo não abrir, a janela de antes volta.
            Err(e) => {
                eprintln!("não foi possível abrir a versão nova: {e}");
                run(&base, Some(resume), None)
            }
        },
        _ => result,
    };
    match result {
        Ok(()) => ExitCode::SUCCESS,
        Err(e) => {
            eprintln!("{e}");
            render::alert(
                "Não foi possível abrir a janela do BuscaLogo Agent. \
                 Reinicie o computador e, se continuar, atualize o driver de vídeo.",
            );
            ExitCode::FAILURE
        }
    }
}

fn run(base: &str, resume: Option<Resume>, relaunch: Option<Arc<Relaunch>>) -> Result<(), eframe::Error> {
    let waker = Waker::default();
    let (tx, events) = channel();

    // Uma segunda execução só mostra a janela da primeira.
    let claim = Slot::new(APP_ID).claim("mostrar", {
        let (tx, waker) = (tx.clone(), waker.clone());
        move |request| {
            (request == "mostrar").then(|| {
                let _ = tx.send(Event::ShowWindow);
                waker.wake();
                "ok".to_owned()
            })
        }
    });
    let Claim::First(_guard) = claim else {
        println!("O app já está aberto.");
        return Ok(());
    };

    let store = config::Store::open();
    let config = store.load();
    fastframe_titlebar::init();
    fastframe_titlebar::set_enabled(true);
    let service = {
        let waker = waker.clone();
        let daemon = Daemon::find(base).into();
        let mut service = Service::new(Client::new(base.to_owned()), tx, move || waker.wake());
        service.daemon = daemon;
        service.version = VERSION;
        service.autostart = Folders::here();
        service
    };
    let desktop = desktop::Desktop::new(&waker);
    let session = Session::new(base, &waker);
    let mut app = ui::App::new(ui::Parts { store, config, service, events, desktop, session, relaunch });
    if let Some(resume) = resume {
        app.resume(resume);
    }

    let hidden = resume.is_some_and(|r| r.hidden);
    Shell::new(app, &waker).start_hidden(hidden).run(|lease| {
        #[cfg(target_os = "linux")]
        buscalogo_agent_ui::opening::started();
        let options = render::options(lease.peek(ui::App::viewport), lease.peek(ui::App::first_time));
        let window = move |cc: &eframe::CreationContext<'_>| {
            #[cfg(windows)]
            render::round_corners(cc);
            let app = lease.take(&cc.egui_ctx);
            Ok(Box::new(ui::Window::new(&cc.egui_ctx, app)) as Box<dyn eframe::App>)
        };
        eframe::run_native(APP_ID, options, Box::new(window))
    })
}
