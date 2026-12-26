//! O estado dos certificados, usado por Situação e Ajustes.

use std::time::{Duration, Instant};

use crate::api::ApiError;
use crate::api::models::Certificate;
use crate::service::Service;
use crate::ui::widgets::Tone;

/// O Agent examina os navegadores a cada consulta, o que leva quase meio
/// segundo: ela só é feita com uma dessas telas aberta, e poucas vezes.
const REFRESH: Duration = Duration::from_secs(60);

#[derive(Default)]
pub struct Certificates {
    pub known: Option<Certificate>,
    pub failed: bool,
    asking: bool,
    /// A consulta em andamento é de antes de uma mudança.
    stale: bool,
    asked: Option<Instant>,
}

impl Certificates {
    /// O que se sabe pode ter mudado: pergunta de novo.
    pub fn refresh(&mut self) {
        self.asked = None;
        self.stale = self.asking;
    }

    /// Chamado a cada quadro das telas que mostram os certificados.
    pub fn poll(&mut self, service: &Service) {
        if !self.asking && self.asked.is_none_or(|t| t.elapsed() >= REFRESH) {
            self.asking = true;
            self.asked = Some(Instant::now());
            service.certificate();
        }
    }

    pub fn received(&mut self, result: Result<Certificate, ApiError>) {
        self.asking = false;
        if std::mem::take(&mut self.stale) {
            self.asked = None;
            return;
        }
        self.failed = result.is_err();
        // Uma falha passageira não apaga o que já se sabia.
        if let Ok(c) = result {
            self.known = Some(c);
        }
    }
}

/// Quem confia nos certificados do BuscaLogo, sem prometer mais do que o Agent
/// sabe: ele só informa onde encontrou o certificado, nunca onde ele falta.
/// `None` se a versão não informa.
pub fn trust(c: &Certificate, windows: bool) -> Option<(Tone, &'static str, String)> {
    const OTHER: &str = "Outro navegador pode mostrar aviso.";
    let system = c.system_trust_installed?;
    let found = c.browser_profiles.names();
    // Sem a lista, o Agent só repete a resposta do sistema.
    Some(match (system, found.is_empty()) {
        (true, false) => (
            Tone::Good,
            "O computador e pelo menos um navegador confiam",
            format!("Certificado encontrado em: {}. {OTHER}", found.join("; ")),
        ),
        (false, false) => (
            Tone::Attention,
            "Pelo menos um navegador confia, mas o computador não",
            format!("Certificado encontrado em: {}. {OTHER}", found.join("; ")),
        ),
        (true, true) if windows => (
            Tone::Good,
            "O computador confia",
            "Edge e Chrome usam a confiança do Windows. O Firefox pode mostrar aviso.".into(),
        ),
        (true, true) => (
            Tone::Attention,
            "O computador confia, mas não dá para confirmar os navegadores",
            "Se um navegador mostrar aviso nos sites .bl e .lo, instale o certificado de novo.".into(),
        ),
        (false, true) => (
            Tone::Attention,
            "Este computador ainda não confia nos certificados do BuscaLogo",
            "Os sites .bl e .lo abrem com aviso no navegador.".into(),
        ),
    })
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn nao_promete_mais_do_que_o_agent_sabe() {
        let read = |json: &str| trust(&serde_json::from_str::<Certificate>(json).unwrap(), false);
        assert_eq!(read("{}"), None);
        let (tone, text, detail) = read(
            r#"{"system_trust_installed":true,"browser_trust_installed":true,
                "browser_profiles":["/home/x/.pki/nssdb","/home/x/.mozilla/firefox/abc"]}"#,
        )
        .unwrap();
        assert_eq!((tone, text), (Tone::Good, "O computador e pelo menos um navegador confiam"));
        assert!(detail.starts_with("Certificado encontrado em: Chrome e parecidos; Firefox."), "{detail}");
        assert!(detail.contains("Outro navegador pode mostrar aviso"));
        // No Windows, o Agent não examina os navegadores.
        let windows =
            r#"{"system_trust_installed":true,"browser_trust_installed":true,"browser_profiles":null}"#;
        assert_eq!(read(windows).unwrap().0, Tone::Attention);
        let c: Certificate = serde_json::from_str(windows).unwrap();
        let (tone, text, detail) = trust(&c, true).unwrap();
        assert_eq!((tone, text), (Tone::Good, "O computador confia"));
        assert!(detail.contains("Firefox pode mostrar aviso"));
        // Um editor de código não é um navegador.
        let editor = r#"{"system_trust_installed":true,"browser_profiles":["/home/x/.config/Code/y"]}"#;
        assert!(read(editor).unwrap().1.contains("não dá para confirmar"));
        assert_eq!(read(r#"{"system_trust_installed":false}"#).unwrap().0, Tone::Attention);
    }
}
