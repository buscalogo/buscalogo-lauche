//! Janela nativa do BuscaLogo Agent.
//!
//! O app só conversa com o Agent que já está em execução neste computador,
//! pela API local. Ele não inicia, não para e não instala o serviço.

pub mod api;
pub mod config;
pub mod desktop;
pub mod domains;
pub mod identity;
pub mod memory;
pub mod render;
pub mod secret;
pub mod service;
pub mod ui;
