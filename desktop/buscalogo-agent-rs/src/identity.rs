//! Identificadores deste app.
//!
//! São diferentes dos da janela Neutralino (`com.buscalogo.agent.desktop`)
//! para as duas conviverem enquanto a nova não a substitui.

/// ID da aplicação (classe da janela e trava de instância única).
pub const APP_ID: &str = "com.buscalogo.agent.ui";

/// Nome mostrado na janela e na bandeja.
pub const APP_NAME: &str = "BuscaLogo Agent";

/// Pasta de configuração: `~/.config/buscalogo-agent-ui`.
pub const APP_SLUG: &str = "buscalogo-agent-ui";

/// Onde o Agent atende neste computador.
pub const DEFAULT_API: &str = "http://127.0.0.1:9970";

/// Troca o endereço do Agent nos testes, como `--api`.
pub const API_ENV: &str = "BUSCALOGO_AGENT_API";
