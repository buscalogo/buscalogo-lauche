Cliente leve para quem só quer **abrir os sites `.bl` e `.lo`** da rede BuscaLogo. Não precisa de conta nem de configuração.

## Windows 10 ou 11 (64 bits)

1. Baixe `BuscaLogoDNS-@VER@-setup.exe` e abra.
2. O instalador ainda não tem assinatura digital, então o Windows pode mostrar "O Windows protegeu o computador". Clique em **Mais informações** e em **Executar assim mesmo**.
3. Clique em **Instalar** e depois em **Abrir o BuscaLogo**.

## Ubuntu / Debian (amd64)

```bash
sudo apt install ./buscalogo-dns_@VER@_amd64.deb
```

## Digitar o endereço no navegador

- **Firefox:** digite só o nome, como `padaria.bl`. Se o Firefox estava aberto na instalação, feche e abra de novo.
- **Chrome, Edge e Brave:** na primeira visita a cada site, digite uma barra no final, como `padaria.bl/`. Depois basta o nome. Sem a barra, esses navegadores fazem uma pesquisa, porque ainda não conhecem `.bl` e `.lo`.

## Ter o seu próprio domínio

Abra **Meus domínios** e clique em **Abrir o registro.bl**. O site usa este computador como a sua conta: não há e-mail nem senha. Depois de registrar, guarde o **código de recuperação**, porque ele é a única forma de recuperar os domínios se o computador quebrar.

Para publicar sites a partir do seu computador, é preciso o BuscaLogo Agent completo.

## O que muda no computador

- O DNS do BuscaLogo é usado só para `.bl` e `.lo`; o resto da internet continua igual.
- O certificado raiz da rede BuscaLogo é adicionado ao sistema, para os sites abrirem sem aviso de segurança.
- O Firefox passa a reconhecer `.bl` e `.lo` como sites.
- O programa se atualiza sozinho. Dá para desligar em **Detalhes técnicos**.
- Desinstalar desfaz tudo.

Quem tem a versão 0.1.27 precisa baixar e instalar esta por cima uma vez: aquela ainda não se atualizava sozinha.

## Situação desta versão (pré-lançamento)

- Windows: testado no Windows 11. Ainda não testado no Windows 10.
- Linux: a versão 0.1.30 foi testada no Ubuntu 26.04.
- Não funciona junto com o BuscaLogo Agent completo.
