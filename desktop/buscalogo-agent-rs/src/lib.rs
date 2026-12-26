//! Janela nativa do BuscaLogo Agent.
//!
//! O app conversa com o Agent deste computador pela API local. Se ele não
//! estiver em execução, o app o abre; ao sair, encerra só o que ele abriu.

pub mod api;
pub mod autostart;
pub mod config;
pub mod daemon;
pub mod desktop;
pub mod domains;
pub mod identity;
pub mod memory;
#[cfg(target_os = "linux")]
pub mod opening;
pub mod relaunch;
pub mod render;
pub mod secret;
pub mod service;
pub mod session;
pub mod ui;
