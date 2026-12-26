//! Senhas e cópias de segurança: ficam na memória só enquanto são usadas, são
//! apagadas ao sair dela e não aparecem em log.

use std::fmt;
use std::io::Read;
use std::path::{Path, PathBuf};

use serde::Deserialize;
use zeroize::Zeroizing;

/// O Agent recusa senhas menores, e o bcrypt só aceita até 72 bytes.
pub const PASSWORD_MIN: usize = 6;
pub const PASSWORD_MAX: usize = 72;
/// Uma cópia de segurança tem cerca de 1 KB.
const BACKUP_MAX: u64 = 64 * 1024;

const NOT_A_BACKUP: &str = "Esse arquivo não é uma cópia de segurança do BuscaLogo Agent.";

/// Uma senha digitada.
pub struct Password(Zeroizing<String>);

impl Default for Password {
    fn default() -> Self {
        // Com folga: ao crescer, o texto deixaria cópias para trás.
        Self(Zeroizing::new(String::with_capacity(PASSWORD_MAX * 4)))
    }
}

impl Password {
    pub fn get(&self) -> &str {
        &self.0
    }

    /// Para o campo de texto.
    pub fn edit(&mut self) -> &mut String {
        &mut self.0
    }

    /// Tira a senha do campo, que fica vazio.
    pub fn take(&mut self) -> Self {
        std::mem::take(self)
    }

    /// O problema da senha escolhida, se houver.
    pub fn problem(&self) -> Option<&'static str> {
        // O Agent conta bytes; contar letras aqui é mais rígido e mais claro.
        if self.0.chars().count() < PASSWORD_MIN {
            Some("A senha precisa ter pelo menos 6 letras ou números.")
        } else if self.0.len() > PASSWORD_MAX {
            Some("Essa senha é comprida demais. Use até 72 letras sem acento.")
        } else {
            None
        }
    }
}

impl From<&str> for Password {
    fn from(text: &str) -> Self {
        let mut out = Self::default();
        out.0.push_str(text);
        out
    }
}

impl fmt::Debug for Password {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        f.write_str("Password(…)")
    }
}

/// Uma cópia de segurança já conferida. Contém a chave da conta.
pub struct Backup {
    bytes: Zeroizing<Vec<u8>>,
    username: String,
}

impl fmt::Debug for Backup {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        f.write_str("Backup(…)")
    }
}

/// Emprestado do arquivo, para não espalhar cópias da chave.
#[derive(Deserialize)]
struct Contents<'a> {
    user: Owner,
    #[serde(borrow, default, rename = "privateKey")]
    private_key: Option<&'a str>,
}

#[derive(Deserialize)]
#[serde(rename_all = "camelCase")]
struct Owner {
    id: String,
    username: String,
    #[serde(default)]
    public_key: String,
}

impl Backup {
    pub fn read(path: &Path) -> Result<Self, &'static str> {
        const UNREADABLE: &str = "Não foi possível ler esse arquivo.";
        let file = std::fs::File::open(path).map_err(|_| UNREADABLE)?;
        let size = usize::try_from(BACKUP_MAX).unwrap_or_default() + 1;
        let mut bytes = Zeroizing::new(Vec::with_capacity(size));
        file.take(BACKUP_MAX + 1).read_to_end(&mut bytes).map_err(|_| UNREADABLE)?;
        Self::parse(bytes)
    }

    /// O Agent troca a chave deste computador antes de conferir o arquivo, e
    /// cria uma nova se ele não tiver nenhuma. Por isso tudo é conferido aqui.
    pub fn parse(bytes: Zeroizing<Vec<u8>>) -> Result<Self, &'static str> {
        if bytes.len() as u64 > BACKUP_MAX {
            return Err(NOT_A_BACKUP);
        }
        let contents: Contents = serde_json::from_slice(&bytes).map_err(|_| NOT_A_BACKUP)?;
        let Contents { user, private_key } = contents;
        if user.id.is_empty() || user.username.trim().is_empty() {
            return Err(NOT_A_BACKUP);
        }
        let key = private_key.unwrap_or_default().trim();
        if key.is_empty() {
            return Err(
                "Esse arquivo não tem a chave dos seus domínios. Use o que foi salvo pelo BuscaLogo Agent.",
            );
        }
        // Ed25519 em hexadecimal: a segunda metade é a chave pública.
        let whole = key.len() == 128 && key.bytes().all(|b| b.is_ascii_hexdigit());
        if !whole || !(user.public_key.is_empty() || key[64..].eq_ignore_ascii_case(&user.public_key)) {
            return Err("Esse arquivo está danificado. Tente outra cópia.");
        }
        Ok(Self { username: user.username.trim().to_owned(), bytes })
    }

    pub fn username(&self) -> &str {
        &self.username
    }

    /// Grava a cópia em um arquivo que só esta pessoa pode ler, e devolve onde.
    /// O arquivo provisório fica na mesma pasta, com a mesma proteção.
    pub fn save(&self, chosen: &Path) -> Result<Saved, &'static str> {
        const FAILED: &str = "Não foi possível salvar nesse lugar. Escolha outra pasta.";
        let mut name = chosen.file_name().ok_or(FAILED)?.to_owned();
        let complete = chosen.extension().is_some_and(|e| e.eq_ignore_ascii_case("json"));
        if !complete {
            name.push(".json");
        }
        let folder = chosen.parent().and_then(|p| p.canonicalize().ok()).ok_or(FAILED)?;
        let mut path = folder.join(name);
        if !complete && path.exists() {
            // A janela do sistema só perguntou pelo nome sem o final.
            return Err("Já existe um arquivo com esse nome. Escolha outro nome.");
        }
        if path.is_symlink() {
            path = path.canonicalize().map_err(|_| FAILED)?;
        }
        if temporary(&path) {
            return Err("Essa pasta é apagada quando o computador reinicia. Escolha outra.");
        }
        fastframe_file::write_private(&path, self.json()).map_err(|e| {
            eprintln!("cópia de segurança: {:?}", e.kind());
            FAILED
        })?;
        Ok(Saved { protected: protected(&path), path })
    }

    /// O arquivo, como foi lido.
    pub fn json(&self) -> &[u8] {
        &self.bytes
    }
}

/// Onde a cópia ficou.
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct Saved {
    pub path: PathBuf,
    /// Falso em discos que não separam os arquivos por pessoa, como a maioria
    /// dos pen drives.
    pub protected: bool,
}

impl Saved {
    /// O lugar como a pessoa o conhece, sem o `\\?\` que o Windows acrescenta.
    pub fn place(&self) -> String {
        let path = self.path.display().to_string();
        if let Some(share) = path.strip_prefix(r"\\?\UNC\") {
            return format!(r"\\{share}");
        }
        path.strip_prefix(r"\\?\").map(str::to_owned).unwrap_or(path)
    }
}

fn temporary(path: &Path) -> bool {
    let common = ["/tmp", "/var/tmp", "/dev/shm"].map(PathBuf::from);
    let own = std::env::temp_dir();
    let own = own.canonicalize().unwrap_or(own);
    common.iter().chain([&own]).any(|folder| path.starts_with(folder))
}

#[cfg(unix)]
fn protected(path: &Path) -> bool {
    use std::os::unix::fs::PermissionsExt;
    path.metadata().is_ok_and(|m| m.permissions().mode() & 0o077 == 0)
}

/// No Windows vale a proteção da pasta.
#[cfg(not(unix))]
fn protected(_: &Path) -> bool {
    true
}

#[cfg(test)]
mod tests {
    use super::*;

    fn parse(text: &str) -> Result<Backup, &'static str> {
        Backup::parse(Zeroizing::new(text.as_bytes().to_vec()))
    }

    #[test]
    fn confere_a_copia_antes_de_enviar() {
        let (seed, public) = ("ab".repeat(32), "cd".repeat(32));
        let file = |key: &str, public: &str| {
            format!(r#"{{"user":{{"id":"1","username":"ana","publicKey":"{public}"}},"privateKey":"{key}"}}"#)
        };
        assert_eq!(parse(&file(&format!("{seed}{public}"), &public)).unwrap().username(), "ana");
        assert!(parse(&file(&format!("{seed}{public}"), &public.to_uppercase())).is_ok());
        // Sem a chave, o Agent criaria outra e os domínios ficariam sem dono.
        assert!(parse(r#"{"user":{"id":"1","username":"ana"}}"#).unwrap_err().contains("não tem a chave"));
        assert!(parse(&file("", &public)).unwrap_err().contains("não tem a chave"));
        for key in ["ab".repeat(20), "zz".repeat(64), format!("{public}{seed}"), "é".repeat(64)] {
            assert!(parse(&file(&key, &public)).unwrap_err().contains("danificado"));
        }
        for bad in ["", "oi", "[]", "{}", r#"{"user":{"id":"","username":"a"},"privateKey":"x"}"#] {
            assert_eq!(parse(bad).unwrap_err(), NOT_A_BACKUP);
        }
        assert_eq!(parse(&" ".repeat(70_000)).unwrap_err(), NOT_A_BACKUP);
    }

    #[test]
    fn segredos_nao_aparecem_em_log() {
        let password = Password::from("minha-senha");
        assert!(!format!("{password:?}").contains("minha"));
        assert!(Password::from("curta").problem().is_some());
        assert!(password.problem().is_none());
        assert!(Password::from("é".repeat(40).as_str()).problem().is_some());
        let mut field = Password::from("x");
        assert_eq!((field.take().get(), field.get()), ("x", ""));
    }
}
