// Roda as funções de conta do painel (frontend/app.js) numa página e num Agent simulados.
// Uso: node conta_painel.js caminho/do/app.js
const assert = require("assert");
const src = require("fs").readFileSync(process.argv[2], "utf8");
const a = src.indexOf("function setSetupGate("), b = src.indexOf("// Perfil só-DNS", a);
const c = src.indexOf("function applyAccountMe("), d = src.indexOf("function saveTextViaShell(");
assert(a > 0 && b > a && c > b && d > c, "o app.js mudou de forma: ajuste os recortes");

function pagina(agente) {
  const els = {};
  const caixa = {}; // o <details> em volta de cada campo
  const $ = (s) => els[s] ??= {
    value: "", textContent: "", style: { display: "none" }, setAttribute() {}, classList: { toggle() {} },
    closest: () => (caixa[s] ??= { open: false }),
  };
  const p = { $, avisos: [], pedidos: [], aceita: true, mensagens: [] };
  const window = { confirm: (t) => (p.avisos.push(t.split("\n")[0]), p.aceita) };
  const fetch = async (url, o) => {
    const corpo = o?.body ? JSON.parse(o.body) : null;
    if (corpo) p.pedidos.push(corpo);
    const [status, json] = agente(url.replace("/api/account/", ""), corpo);
    return { ok: status < 300, status, json: async () => json };
  };
  const msg = (t) => p.mensagens.push(t);
  const document = { body: { classList: { toggle() {} } }, querySelector: () => null };
  const nomes = "applyAccountMe, refreshAccountInfo, gateNewAccount, gateLogin, gateImport, setupRegister";
  Object.assign(p, new Function("$", "window", "fetch", "document", "toast", "showAccountMsg", "showSetupMsg", "showGateLoginMsg", "applyDNSProfile",
    `${src.slice(a, b)}\n${src.slice(c, d)}\nreturn { ${nomes} };`)(
    $, window, fetch, document, () => {}, msg, msg, msg, () => {}));
  p.saida = () => $("#gate-lost-key").style.display !== "none";
  p.entrada = () => $("#setup-panel-login").style.display !== "none";
  p.formNova = () => $("#gate-new-username").closest("details");
  return p;
}

// Agente com o estado da conta: chave é "ok", "ausente"…; cadastro diz se há conta.
function agente(e) {
  const me = () => ({
    has_account: e.cadastro, logged_in: e.dentro, user: e.dentro ? { username: "ana" } : undefined,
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
    p.aceita = false; await p.setupRegister();
    assert.match(p.avisos[0], /não o cadastro dela/); assert(!e.trocas);
    p.aceita = true; await p.setupRegister();
    assert(e.trocas === 1 && !("chave_perdida" in p.pedidos.at(-1)) && p.$("#setup-orphan-key").style.display === "none");
  }
  { // computador novo: nenhum aviso
    const p = pagina(agente({ cadastro: false }));
    await p.refreshAccountInfo(); await p.setupRegister();
    assert(p.avisos.length === 0 && p.$("#setup-orphan-key").style.display === "none");
  }
  console.log("ok");
})().catch((e) => { console.error(e.message); process.exit(1); });
