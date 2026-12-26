//! No Windows, o ícone e a versão que o sistema mostra ficam dentro do programa.

use winresource::{VersionInfo, WindowsResource};

fn main() {
    println!("cargo:rerun-if-env-changed=BUSCALOGO_VERSION");
    println!("cargo:rerun-if-changed=../../VERSION");
    println!("cargo:rerun-if-changed=assets/icone.ico");
    if std::env::var("CARGO_CFG_TARGET_OS").is_ok_and(|os| os == "windows") {
        resources().expect("recursos do Windows: falta o windres (MinGW) ou o rc.exe");
    }
}

fn resources() -> std::io::Result<()> {
    // A mesma versão do Agent, que vem no mesmo instalador. Tem de crescer a cada
    // versão: o MSI não troca um programa por outro de versão menor, ou sem ela,
    // e ainda apaga o antigo.
    let version = std::env::var("BUSCALOGO_VERSION").or_else(|_| std::fs::read_to_string("../../VERSION"))?;
    let version = version.trim();
    let number = version.split('.').chain(["0", "0", "0"]).take(4);
    let number = number.fold(0, |all, part| all << 16 | part.parse::<u64>().unwrap_or(0));
    WindowsResource::new()
        .set_icon("assets/icone.ico")
        .set_language(0x0416)
        .set_version_info(VersionInfo::FILEVERSION, number)
        .set_version_info(VersionInfo::PRODUCTVERSION, number)
        .set("FileVersion", version)
        .set("ProductVersion", version)
        .set("ProductName", "BuscaLogo Agent")
        // O nome no Gerenciador de Tarefas e no aviso do instalador.
        .set("FileDescription", "BuscaLogo Agent")
        .compile()
}
