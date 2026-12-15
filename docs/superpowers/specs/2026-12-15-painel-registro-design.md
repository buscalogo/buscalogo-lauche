# Painel do site de registro

Aprovado em 15/12/2026, com a decisão de o site conversar direto com o aplicativo local.

## Objetivo
A pessoa resolve tudo em `registro.bl`: procura e registra o nome, configura o DNS e escolhe o que abre em cada endereço, sem passar pelo painel do Agent.

## O que entra
- **DNS:** endereço principal, subdomínios (`AAAA`) e apelidos (`ALIAS`).
- **Sites:** domínio ou subdomínio que abre um programa deste computador ou da rede local. Só no Agent completo.
- **Domínio:** dados do registro e atalhos para o que continua no aplicativo.

## O que fica fora
- TXT e MX: os programas ainda não respondem esses tipos.
- Publicar pastas, transferir e ver o código de recuperação: só no aplicativo.

## Alternativas
1. **Site conversa com o aplicativo local (escolhida).** Chaves e configurações ficam no PC de cada pessoa.
2. Guardar tudo no servidor do emissor. Recusada: uma invasão lá alcançaria o computador de todos.

## Decisões de construção
- Subdomínios viajam no campo TXT do registro, como `bl1 www AAAA 200::1`. O campo já é assinado pelo dono, e versões antigas aceitam o registro e ignoram o conteúdo.
- O certificado é pedido para o domínio principal, e a CA acrescenta `*.dominio`. Pedir cada subdomínio faria uma CA antiga recusar o certificado inteiro.
- Permissões separadas no aplicativo: `dominios` e `publicar`.
- Destinos de proxy: só IPs deste computador ou da rede local, nunca a API do Agent, o banco de dados ou as portas web do próprio Agent.
