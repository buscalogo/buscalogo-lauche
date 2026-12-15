# Emissor de domínios

O emissor autoriza registros novos de `.bl` e `.lo`. O dono assina o pedido no BuscaLogo DNS, o emissor confere e assina por cima. Mudança de endereço e transferência dependem só da chave do dono e funcionam com o emissor desligado.

O cadastro da pessoa é a chave do programa dela: a criada pelo BuscaLogo DNS ou a da conta do Agent.

## Entrar pelo site

`registro.bl` conversa com o programa em `127.0.0.1:9970`. O navegador pede permissão, e o programa mostra uma página para a pessoa autorizar o site. Depois disso o site lista os domínios, registra nomes e muda endereços. A chave nunca sai do computador. Transferir e ver o código de recuperação só funciona no programa.

O programa só atende `https://registro.bl` e `https://register.bl`, em conexões feitas no próprio computador.

## Chaves

| Chave | Onde fica | Se for perdida |
|---|---|---|
| Principal | Fora do emissor, com cópia de segurança | Não dá mais para trocar o emissor sem uma versão nova dos programas |
| Emissor | `dados/emissor.key`, só no servidor | Crie outra e assine uma política nova |
| Dono | `data/identity/dominios.key`, no computador da pessoa | Só o código de recuperação devolve os domínios |

## Regras

- Quem pede primeiro fica com o nome, com aprovação automática.
- Até 5 domínios por chave.
- Nomes reservados (bancos, governo, marcas) precisam de liberação.
- O domínio aponta só para endereços da rede BuscaLogo.

## Primeira ativação

1. Servidor: `./emissor chave -dir dados`. Anote a chave pública exibida.
2. Computador da chave principal: `dominios-principal chave -key ARQUIVO`. A chave pública exibida entra em `PolicyRoots`, em `internal/ledger/policy.go`.
3. Confira a lista: `dominios-principal lista -registro COPIA`.
4. Assine: `dominios-principal politica -key ARQUIVO -seq 1 -emissor CHAVE -url http://[IP]:4410 -registro COPIA -out politica.json`.
5. Copie `politica.json` para `dados/` no emissor e para `data/politica-dominios.json` do nó. A rede espalha para os demais.
6. Servidor: `pm2 start ecosystem.config.cjs && pm2 save`.

Programas antigos ignoram a política. A proteção só vale nos computadores que já têm a versão nova.

## Dia a dia

```
./emissor listar    -dir dados
./emissor pendentes -dir dados
./emissor liberar   -dir dados nome.bl CHAVE_DO_DONO
./emissor limite    -dir dados CHAVE_DO_DONO 20
./emissor reservar  -dir dados nome
```

As mudanças valem na hora. Faça cópia de segurança da pasta `dados/`, principalmente de `eventos.jsonl`: sem ele o emissor não sabe quais nomes já entregou.

## Trocar o emissor

Crie a chave no servidor novo e assine uma política com `-seq` maior e `-emitidos eventos.jsonl`, para manter os domínios já emitidos.
