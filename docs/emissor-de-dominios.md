# Como os programas falam com a Administração

A Administração é o serviço da BuscaLogo que autoriza registros novos de `.bl` e `.lo`. Este documento descreve só o lado dos programas instalados (BuscaLogo DNS, Agent e Registry): o que eles conferem, o que pedem e o que fazem quando a Administração não responde. O servidor e os procedimentos de quem o opera ficam em um repositório privado.

O dono assina o pedido no computador dele, a Administração confere e assina por cima. Mudança de endereço e transferência dependem só da chave do dono. A chave privada do dono nunca é enviada.

## Regras assinadas

As regras (`ledger.Policy`, em `internal/ledger/policy.go`) são assinadas pela chave principal, que fica fora da rede. Os programas trazem a parte pública dela em `PolicyRoots` e só aceitam regras com essa assinatura.

| Campo | O que diz |
|---|---|
| `seq` | Versão das regras: só uma maior substitui a que está em vigor |
| `issuer` | Chave pública de quem autoriza registros |
| `issuer_urls` | Onde pedir e consultar domínios |
| `ca_urls` | Onde pedir certificados (opcional) |
| `accepted` | Registros anteriores às regras, que continuam valendo |

Cada programa carrega as regras que vieram embutidas (`internal/ledger/politica.json`) e as últimas recebidas, salvas em `data/politica-dominios.json`. Regras novas chegam de outros computadores durante a sincronização. Se a assinatura não conferir, são ignoradas.

Com as regras em vigor, um `REGISTER` só é aceito se o pedido estiver em `accepted` ou levar a autorização (`Grant`): a assinatura de `issuer` sobre o nome, a chave do dono, o pedido e a data. Cada computador confere isso por conta própria, sem perguntar a ninguém.

## Pedir um domínio

O cliente fica em `internal/emissor`. Os endereços de `issuer_urls` são tentados em ordem. Uma recusa explicada (`{"erro": "…"}`) encerra as tentativas e é mostrada à pessoa; uma falha de conexão ou uma resposta de erro sem explicação passa para o próximo endereço. Não é preciso HTTPS: a malha já cifra, e o que vale é a assinatura.

| Chamada | Para quê |
|---|---|
| `POST /api/pedido` | Envia o `REGISTER` assinado pelo dono e recebe o mesmo evento com a autorização. Se o nome já era dessa chave, volta o pedido original |
| `GET /api/dominio/{nome}` | Consulta a situação do nome antes de pedir |
| `GET /api/eventos?desde=N` | Busca as autorizações emitidas a partir da posição `N` |

A busca de emissões roda em segundo plano: tenta a cada minuto até a primeira resposta e depois a cada 10 minutos.

### Entrar pelo site

`registro.bl` conversa com o programa em `127.0.0.1:9970`. O navegador pede permissão, e o programa mostra uma página para a pessoa autorizar o site. O programa só atende `https://registro.bl` e `https://register.bl`, em conexões feitas no próprio computador. A chave nunca sai dele. Transferir um domínio e ver o código de recuperação só funciona no programa.

A chave do dono é a criada pelo BuscaLogo DNS (`data/identity/dominios.key`) ou a da conta do Agent. Se ela for perdida no BuscaLogo DNS, só o código de recuperação devolve os domínios.

## Pedir um certificado

O cliente fica em `internal/ca`. A chave do site é gerada no computador e não sai dele: o programa envia a `POST /api/ca/issue` o pedido de certificado (CSR) e os nomes, assinados com a chave da conta.

**Quando as regras têm `ca_urls`**, os programas que pedem certificado (o Agent) só falam com esses endereços, em ordem. Antes de gravar, conferem que o certificado é da chave pedida, vale para cada domínio e chega à raiz preferida entre as confiáveis (a `rootCA*.pem` de maior número). Um certificado que ainda vale por mais que o prazo de renovação (`ca.renew_before`, 7 dias por padrão) e está na raiz preferida é reaproveitado.

**Quando as regras não têm `ca_urls`**, o Agent procura na rede um Registry que anuncie que emite certificados com uma das raízes confiáveis (`GET /api/ca/status`).

O Registry que tem a chave da raiz assina os certificados dos próprios sites localmente, sem pedir a ninguém. O BuscaLogo DNS não pede certificado de site; ele só usa a raiz para confiar nos sites, e a raiz já vem embutida.

## Quando a Administração não responde

| Situação | O que acontece |
|---|---|
| Domínios já registrados | Continuam resolvendo e sincronizando entre os computadores |
| Mudança de endereço e transferência | Funcionam normalmente |
| Registro novo ou consulta de nome | Falha com "o registro de domínios está fora do ar; tente mais tarde"; nada é gravado, e a pessoa tenta de novo depois |
| Busca de emissões | Tenta de novo sozinha |
| Certificado atual ainda válido (com `ca_urls`) | O Agent continua usando o atual |
| Sem certificado válido (com `ca_urls`) | O Agent usa um certificado autoassinado nos sites até conseguir um; o navegador avisa |

No pedido de renovação feito pela pessoa, a falha é mostrada e o certificado atual permanece no lugar.
