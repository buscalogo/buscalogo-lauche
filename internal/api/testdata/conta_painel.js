// Roda as funções de conta do painel (frontend/app.js) numa página e num Agent simulados.
// Uso: node conta_painel.js caminho/do/app.js
const assert = require("assert");
const src = require("fs").readFileSync(process.argv[2], "utf8");
const a = src.indexOf("function setSetupGate("), b = src.indexOf("// Perfil só-DNS", a);
const c = src.indexOf("function accountIsKnown("), d = src.indexOf("function saveTextViaShell(");
assert(a > 0 && b > a && c > b && d > c, "o app.js mudou de forma: ajuste os recortes");

function pagina(agente) {
  const els = {};
  const caixa = {}; // o <details> em volta de cada campo
  const $ = (s) => els[s] ??= {
    value: "", textContent: "", style: { display: "none" }, setAttribute() {}, classList: { toggle() {} },
    closest: () => (caixa[s] ??= { open: false }),
  };
  const p = { $, avisos: [], pedidos: [], aceita: true, mensagens: [], esperas: 0, agora: 1e12, reparos: 0 };
  const window = { confirm: (t) => (p.avisos.push(t.split("\n")[0]), p.aceita) };
  const fetch = async (url, o) => {
    if (url === "/api/couchdb/repair") {
      p.reparos++;
      const [status, json] = p.repara();
      return { ok: status < 300, status, json: async () => json };
    }
    const corpo = o?.body ? JSON.parse(o.body) : null;
    if (corpo) p.pedidos.push(corpo);
    const [status, json] = await agente(url.replace("/api/account/", ""), corpo); // um erro aqui é falha de rede
    return { ok: status < 300, status, json: async () => (typeof json === "string" ? JSON.parse(json) : json) };
  };
  const msg = (t) => p.mensagens.push(t);
  const document = { body: { classList: { toggle() {} } }, querySelector: () => null };
  const espera = (f, ms) => (ms === 3000 ? p.demora = f : (p.esperas++, setTimeout(f, 1))); // o relógio do painel, sem a demora
  const Date = { now: () => p.agora };
  const nomes = "applyAccountMe, refreshAccountInfo, bootAccountGate, gateNewAccount, gateLogin, gateImport, waitImport, repairDatabase, setupRegister";
  Object.assign(p, new Function("$", "window", "fetch", "document", "toast", "showAccountMsg", "showSetupMsg", "showGateLoginMsg", "applyDNSProfile", "setTimeout", "Date",
    `let dnsProfileApplied = false;\n${src.slice(a, b)}\n${src.slice(c, d)}\nreturn { ${nomes} };`)(
    $, window, fetch, document, () => {}, msg, msg, msg, () => {}, espera, Date));
  p.saida = () => $("#gate-lost-key").style.display !== "none";
  p.entrada = () => $("#setup-panel-login").style.display !== "none";
  p.tela = () => ["register", "login", "wait"].filter((n) => $(`#setup-panel-${n}`).style.display !== "none").join() || ($("#setup-gate").style.display === "none" ? "painel" : "nada");
  p.convida = () => p.tela() === "register" && $("#setup-title").textContent === "Crie sua conta";
  p.formNova = () => $("#gate-new-username").closest("details");
  return p;
}

// Agente com o estado da conta: chave é "ok", "ausente"…; cadastro diz se há conta.
function agente(e) {
  const me = () => ({
    has_account: e.cadastro, logged_in: !!e.dentro, setup_required: !e.cadastro && !e.chave, user: e.dentro ? { username: "ana" } : undefined,
    ...(e.dentro ? { chave: "ok" } : e.chave ? { chave: e.chave } : {}),
  });
  return (rota, corpo) => {
    if (rota === "me") return [200, me()];

    if (rota === "import") { Object.assign(e, { chave: "ok", cadastro: true, dentro: true }); return [200, { me: me() }]; }
    if (rota === "login") {
      if (e.chave !== "ok") return [409, { error: "sem chave", chave_ausente: true, chave_danificada: e.chave === "danificada" }];
      e.dentro = true; return [200, { me: me() }];
    }
    if (!corpo.substituir_conta && e.chave) return [409, { error: "já tem conta", conta_existente: true }];
    if (corpo.chave_perdida && e.chave === "ok") return [409, { error: "a chave está funcionando", conta_existente: true, chave: "ok" }];
    Object.assign(e, { chave: "ok", cadastro: true, dentro: true, trocas: (e.trocas || 0) + 1 });
    return [200, { me: me() }];
  };
}

const preenche = (p) => { for (const c of ["username", "password", "password-confirm"]) p.$(`#gate-new-${c}`).value = "secret12"; };

(async () => {
  for (const situacao of ["ausente", "danificada", "outra"]) {
    for (const volta of ["gateImport", "gateNewAccount"]) {
      const e = { chave: situacao, cadastro: true };
      const p = pagina(agente(e));
      await p.refreshAccountInfo();
      assert(p.entrada() && p.saida(), `${situacao}: a saída não apareceu`);
      // Consultar de novo não reabre o que a pessoa fechou, nem apaga o que ela escreveu.
      p.$("#gate-import-file").closest().open = false; p.formNova().open = true; preenche(p);
      await p.refreshAccountInfo();
      assert(!p.$("#gate-import-file").closest().open && p.formNova().open && p.$("#gate-new-password").value, "a consulta mexeu no formulário");
      p.$("#gate-import-file").files = [{ text: async () => "{}" }];
      await p[volta]();
      assert(e.dentro, `${situacao}/${volta}: não entrou: ${p.mensagens}`);
      if (volta === "gateNewAccount") {
        assert.match(p.avisos[0], /sumiu ou está danificada/);
        assert.deepStrictEqual([p.pedidos.at(-1).substituir_conta, p.pedidos.at(-1).chave_perdida], [true, true]);
      }
      e.dentro = false; // saiu, sem recarregar a página
      await p.refreshAccountInfo();
      assert(p.entrada() && !p.saida(), `${situacao}/${volta}: a saída continuou depois de recuperar`);
      assert(!p.formNova().open && !p.$("#gate-new-password").value, "sobrou o formulário preenchido");
    }
  }

  { // conta que funciona: nunca aparece, nem com a senha errada
    const e = { chave: "ok", cadastro: true };
    const p = pagina(agente(e));
    await p.refreshAccountInfo(); assert(p.entrada() && !p.saida());
    await p.gateLogin(); assert(!p.saida());
    e.dentro = false; await p.refreshAccountInfo(); assert(!p.saida());
    // Trocar uma conta que funciona usa o aviso dela, com o conselho do backup.
    p.$("#setup-username").value = "b"; await p.setupRegister();
    assert.match(p.avisos[0], /já tem uma conta/); assert(!("chave_perdida" in p.pedidos.at(-1)));
  }

  { // a página ficou com a situação antiga: o Agent recusa e a saída some
    const e = { chave: "ausente", cadastro: true };
    const p = pagina(agente(e));
    await p.refreshAccountInfo(); e.chave = "ok"; preenche(p);
    await p.gateNewAccount();
    assert(!e.trocas && !p.saida() && /funcionando/.test(p.mensagens.at(-1)), "trocou uma conta que funciona");
  }

  { // entrar avisa a falta da chave mesmo quando a consulta não diz (painel pela rede)
    const p = pagina((rota) => rota === "me" ? [200, { has_account: true, logged_in: false }] : [409, { error: "x", chave_ausente: true }]);
    await p.refreshAccountInfo(); assert(!p.saida());
    await p.gateLogin(); assert(p.saida());
    await p.refreshAccountInfo(); assert(p.saida(), "a consulta sem a situação escondeu a saída");
  }

  { // chave sem cadastro: aviso próprio, na tela de cadastro
    const e = { chave: "sem_cadastro", cadastro: false };
    const p = pagina(agente(e));
    await p.refreshAccountInfo();
    assert(!p.entrada() && !p.saida() && p.$("#setup-orphan-key").style.display === "block" && p.$("#setup-import-file").closest().open);
    assert(!p.convida(), "convidou a criar conta com a chave de outra no computador");
    p.aceita = false; await p.setupRegister();
    assert.match(p.avisos[0], /não o cadastro dela/); assert(!e.trocas);
    p.aceita = true; await p.setupRegister();
    assert(e.trocas === 1 && !("chave_perdida" in p.pedidos.at(-1)) && p.$("#setup-orphan-key").style.display === "none");
  }
  { // o Agent não deixa certeza de que falta a conta: esperar, nunca convidar a criar outra
    const cai = () => { throw new TypeError("Failed to fetch"); };
    const falhas = {
      "rede": cai,
      "Forbidden": () => [403, "Forbidden"],
      "erro com JSON": () => [500, { has_account: false, setup_required: true }],
      "texto": () => [200, "<html>"],
      "null": () => [200, null],
      "vazio": () => [200, {}],
      "sem setup_required": () => [200, { ok: true, has_account: false, logged_in: false }],
      "serviço indisponível": () => [200, { ok: true, logged_in: false, setup_required: false, conta_indisponivel: true, error: "serviço de conta indisponível" }],
      "indisponível, no formato antigo": () => [200, { ok: true, logged_in: false, has_account: false, setup_required: true, error: "serviço de conta indisponível", conta_indisponivel: true }],
    };
    for (const [nome, falha] of Object.entries(falhas)) {
      for (const inicio of ["bootAccountGate", "refreshAccountInfo"]) {
        // Quem já estava dentro, ou quem está abrindo a janela; o Agent volta depois de 30 tentativas.
        const e = { chave: "ok", cadastro: true, dentro: true };
        const bom = agente(e);
        let faltam = inicio === "bootAccountGate" ? 30 : 0;
        const p = pagina((rota, corpo) => (rota === "me" && faltam-- > 0 ? falha() : bom(rota, corpo)));
        if (inicio === "refreshAccountInfo") { await p.refreshAccountInfo(); assert.equal(p.tela(), "painel"); faltam = 30; }
        const fim = p[inicio]();
        await new Promise((r) => setTimeout(r, 5));
        assert.equal(p.tela(), "wait", `${nome}/${inicio}: mostrou ${p.tela()}`);
        const texto = p.$("#setup-wait-msg").textContent, calma = p.$("#setup-wait-calm").style.display !== "none";
        // Só quem tem conta, e a página sabe disso, lê que ela não foi apagada.
        assert.equal(calma, inicio === "refreshAccountInfo", `${nome}/${inicio}: aviso sobre a conta`);
        if (inicio === "bootAccountGate") assert.equal(texto, "O BuscaLogo ainda está iniciando. Tentando de novo…", nome);
        else if (/indisponível/.test(nome)) assert.match(texto, /serviço de conta indisponível.*Tentando de novo/i, nome);
        else assert.equal(texto, "Não foi possível consultar a conta. Tentando de novo…", nome);
        await fim;
        for (let i = 0; i < 200 && p.tela() === "wait"; i++) await new Promise((r) => setTimeout(r, 2));
        assert.equal(p.tela(), "painel", `${nome}/${inicio}: não voltou sozinho`);
        const antes = p.esperas; await new Promise((r) => setTimeout(r, 20));
        assert.equal(p.esperas, antes, `${nome}/${inicio}: continuou perguntando depois de saber`);
      }
    }
  }
  { // o banco não abre: depois de um minuto há o que fazer, e nunca é criar uma conta
    const fora = [200, { ok: true, logged_in: false, setup_required: false, conta_indisponivel: true, error: "o banco de dados da conta ainda não respondeu" }];
    const dentro = [200, { ok: true, has_account: true, logged_in: true, user: { username: "ana" } }];
    let me = fora, importa = [400, { error: "senha curta" }];
    const p = pagina((rota) => (rota === "me" ? me : importa));
    const saida = () => p.$("#setup-wait-exit").style.display !== "none";
    const um = async (f) => { f(); for (let i = 0; i < 50; i++) await new Promise((r) => setTimeout(r, 1)); };
    await um(() => p.refreshAccountInfo()); assert(p.tela() === "wait" && !saida(), "ofereceu cedo demais");
    p.agora += 59e3; await um(() => {}); assert(!saida());
    p.agora += 2e3; await um(() => {});
    assert(p.tela() === "wait" && saida(), "um minuto depois não há saída");
    assert.match(p.$("#setup-wait-msg").textContent, /^O banco de dados da conta ainda não respondeu\. /);
    // Uma falha de rede no meio não tira o formulário de quem está escrevendo.
    me = [403, "x"]; await um(() => {}); assert(saida()); me = fora;

    p.repara = () => [409, { error: "já está sendo reparado" }];
    await p.repairDatabase(); assert.equal(p.$("#setup-wait-result").textContent, "O banco de dados já está sendo reparado. Aguarde um pouco."); // não é falha
    p.repara = () => [500, { error: "sem espaço" }];
    await p.repairDatabase(); assert.match(p.$("#setup-wait-result").textContent, /não funcionou: sem espaço/);
    assert(!p.$("#wait-repair").disabled && p.reparos === 2);
    await p.waitImport(); assert.match(p.$("#setup-wait-result").textContent, /Selecione o arquivo/);
    p.$("#wait-import-file").files = [{ text: async () => "{}" }];
    await p.waitImport(); assert.match(p.$("#setup-wait-result").textContent, /senha curta/); assert.equal(p.tela(), "wait");
    importa = [200, { ok: true, me: dentro[1] }]; me = dentro;
    await p.waitImport(); assert.equal(p.tela(), "painel", "restaurar o backup não abriu o painel");
    assert(!p.pedidos.some((c) => "username" in c));
    me = fora; await p.refreshAccountInfo(); assert(p.tela() === "wait" && !saida(), "a contagem não recomeçou");
    me = dentro;
  }
  { // só falhas de rede: o Agent está parado, e estes botões não serviriam para nada
    const p = pagina(() => { throw new TypeError("x"); });
    await p.refreshAccountInfo(); p.agora += 120e3; await p.refreshAccountInfo();
    assert(p.$("#setup-wait-exit").style.display === "none" && p.$("#setup-wait-calm").style.display === "none");
    assert.equal(p.$("#setup-wait-msg").textContent, "O BuscaLogo não está respondendo. Tentando de novo…");
  }
  { // uma resposta atrasada não desfaz a mais nova
    const presas = [];
    const e = { cadastro: false }, bom = agente(e);
    let prende = false;
    const p = pagina((rota, corpo) => (rota === "me" && prende ? new Promise((r) => presas.push(r)) : bom(rota, corpo)));
    await p.refreshAccountInfo(); prende = true;
    const velha = p.refreshAccountInfo(); await null; prende = false;
    await p.setupRegister(); assert.equal(p.tela(), "painel");
    presas[0]([200, { ok: true, has_account: false, logged_in: false, setup_required: true }]);
    const d = await velha;
    assert.equal(p.tela(), "painel", "a resposta velha trouxe a tela de cadastro de volta");
    assert.equal(d?.logged_in, true);
  }
  { // o primeiro pedido não volta: a página não fica em branco; depois, uma demora não cobre o painel
    let solta;
    const dentro = [200, { ok: true, has_account: true, logged_in: true, user: { username: "ana" } }];
    const p = pagina(() => new Promise((r) => (solta = () => r(dentro))));
    let q = p.refreshAccountInfo(); assert.notEqual(p.tela(), "wait");
    p.demora(); assert.equal(p.tela(), "wait"); assert.match(p.$("#setup-wait-msg").textContent, /ainda está iniciando/);
    solta(); await q; assert.equal(p.tela(), "painel");
    p.demora = null; q = p.refreshAccountInfo(); p.demora?.(); assert.equal(p.tela(), "painel");
    solta(); await q;
  }
  { // pela rede, sem ter entrado: pede a senha, não uma conta nova
    const p = pagina(() => [200, { ok: true, has_account: true, logged_in: false, setup_required: false, login_required: true, locked: true }]);
    await p.refreshAccountInfo(); assert.equal(p.tela(), "login");
  }
  { // chave sem cadastro, vista pela rede, onde o Agent não fala da chave
    const p = pagina(() => [200, { ok: true, has_account: false, logged_in: false, setup_required: false }]);
    await p.refreshAccountInfo(); assert(p.tela() === "register" && !p.convida());
  }

  { // computador novo: nenhum aviso
    const p = pagina(agente({ cadastro: false }));
    await p.bootAccountGate(); assert(p.convida()); await p.setupRegister();
    assert(p.avisos.length === 0 && p.$("#setup-orphan-key").style.display === "none");
  }
  console.log("ok");
  process.exit(0); // as páginas sem resposta continuariam perguntando
})().catch((e) => { console.error(e.message); process.exit(1); });
