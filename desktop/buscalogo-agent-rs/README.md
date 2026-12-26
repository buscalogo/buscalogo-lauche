# Janela do BuscaLogo Agent em Rust

Janela nativa, sem navegador embutido, em egui e FastFrame. Ela conversa com o
`buscalogo-agentd` pela API local dele.

Se ninguém atende na API, a janela abre o Agent, como a Neutralino faz:

- No Linux, abre `buscalogo-agentd --no-tray` ao lado dela, na pasta de cima ou em
  `/opt/buscalogo`. Com `--api`, só vale o que estiver ao lado ou na pasta de cima.
- No Windows instalado, oferece iniciar o serviço `BuscaLogoAgent`, que pede a
  permissão de administrador.
- Fechar a janela deixa o Agent ativo. "Sair", no ícone perto do relógio, encerra
  só o Agent que esta janela abriu; o menu diz qual é o caso. Para parar um Agent
  que já estava aberto, há "Parar o Agent" em Ajustes, com confirmação.
- No Linux, depois de uma atualização, a janela vira o programa novo: o Agent voltou
  em outra versão e o arquivo dela no disco é mais novo. O processo é o mesmo
  (`exec`), com `--retomar janela|icone[-e-agent]`, que diz se ela estava só no ícone
  e se "Sair" ainda para o Agent. Antes ela confere
  se o arquivo é mesmo esta janela e abre (`--ajuda`); se não, a antiga volta. Toda
  versão futura tem de aceitar os dois argumentos.
- No Linux, um pacote instalado pelo terminal não reinicia o Agent. A janela aberta
  se troca um minuto depois, e a nova, ao ver um Agent de versão menor que a dela
  (`BUSCALOGO_VERSION`, que o `make` passa), pede uma vez que ele reinicie.
- No Windows, quem fecha e reabre a janela é o instalador (Restart Manager): ela se
  registra com os mesmos argumentos e sai sem parar o Agent quando ele pede. O
  Windows só reabre programas abertos há mais de um minuto. Se a pessoa escolher não
  fechar, a janela abre o programa novo quando nota a troca, como no Linux.
- Se quem atende é o BuscaLogo DNS (`profile: "dns"` em `/api/status`), a janela
  mostra só Início, Situação e Ajustes, sem conta, domínios, atualização do Agent nem
  "Parar o Agent", que ele recusa. Se ele sair do ar, ela não abre o Agent no lugar.
- O `.exe` precisa da versão que o `build.rs` grava nele, maior a cada lançamento: o
  MSI não troca um programa por outro de versão menor ou sem versão, e apaga o antigo.
  `scripts/confere-versao-exe.py` e `packaging/windows/build.ps1` conferem isso.
  A janela Neutralino tem a versão 0.1.0.0.

```sh
cargo run --release                                  # usa http://127.0.0.1:9970
cargo run --release -- --api http://127.0.0.1:19970  # ou BUSCALOGO_AGENT_API
```

Para mexer na janela sem um Agent de verdade, abra o simulado e aponte para ele:

```sh
cargo run --example servidor_simulado -- 19970 normal
```

Os cenários estão no começo de `examples/servidor_simulado.rs`.

## Onde fica cada coisa

- `src/api/`: cliente HTTP e frases de erro. Nada bruto do servidor vai à tela.
- `src/domains.rs`: o que cada domínio abre e em que situação está. A janela só
  mostra: registrar e ajustar é no site registro.bl.
- `src/daemon.rs`: abrir e encerrar o Agent.
- `src/service.rs`: threads que fazem as consultas, fora da interface.
- `src/relaunch.rs`: a troca pela versão nova. `src/autostart.rs`: se o Agent abre
  sozinho de fato, pelos arquivos que o ambiente gráfico lê.
- `src/session.rs`: no Windows, o pedido para fechar e o registro para reabrir.
- `src/secret.rs`: senhas e cópia de segurança, apagadas da memória depois do uso.
- `src/render.rs`: OpenGL no Linux, DirectX 12 no Windows (que o executa mesmo sem
  placa de vídeo, ao contrário do OpenGL).
- `src/ui/`: telas. `src/desktop.rs`: ícone perto do relógio.
- `tests/`: cliente e interface contra o Agent simulado de `tests/apoio/`.

## Cópia de segurança

Contém a chave da conta. "Salvar como" usa o portal do ambiente gráfico
(`xdg-desktop-portal`) ou, sem ele, o programa `zenity`; não há ligação com GTK. O
arquivo é gravado com permissão 0600, também enquanto é provisório, e nunca em
pasta temporária.

## Conexões que saem desta janela

Tudo passa pela API local do Agent, com uma exceção. Em "Meus domínios", para
dizer se um site está no ar, a própria janela abre uma conexão TCP com o programa
que o atende (no endereço que a pessoa escolheu, neste computador ou em outro da
casa) e a fecha sem enviar nada, a cada 10 segundos enquanto a tela está
aberta. O painel HTML não faz essa conferência. O Agent tem uma parecida,
`/api/site/proxy/testar`, mas só a aceita do site registro.bl. Sem ela, um
programa fechado apareceria "No ar".

"No ar" exige também que o Agent informe o HTTPS funcionando na porta dos sites.
Não é um teste a partir de outro computador da rede.

## Conferir

```sh
cargo fmt --check && cargo clippy --all-targets -- -D warnings && cargo test
cargo build --release --target x86_64-pc-windows-gnu   # precisa do mingw-w64
```

## Pacotes com esta janela

É a janela padrão dos pacotes do Agent:

```bash
make deb                       # dist/buscalogo-agent_VERSÃO_amd64.deb
make msi-stage                 # dist/msi-stage/; no Windows: build.ps1
make deb UI=neutralino         # a janela antiga: dist/buscalogo-agent_VERSÃO_amd64-neutralino.deb
```

O programa entra com o mesmo nome (`buscalogo-agent`), o mesmo `launch.sh` e o mesmo atalho. Não há
`resources.neu` nem dependência de WebKit. O `.deb` pede glibc 2.35 (Ubuntu 22.04, Debian 12) porque
a janela é compilada no computador que gera o pacote, e `scripts/confere-janela-linux.sh` recusa uma
que exija mais. O release a compila à parte, em um Ubuntu 22.04, e a entrega pronta aos outros passos
(`RUST_PRONTA=1`).

No Linux é a janela que inicia o Agent. Se ela não abrir (driver de vídeo, biblioteca que falta), o
`launch.sh` inicia o Agent sem ela e avisa a pessoa, com um botão para o painel. Para saber que ela abriu,
ele cria um arquivo que a janela apaga depois do primeiro quadro (`src/opening.rs`): se ela sair com erro
mais tarde, como no fim da sessão, nada é iniciado. O pacote exige antes de instalar (`Pre-Depends`) as bibliotecas sem as quais a janela não abre em X11; as do Wayland são só
recomendadas.
