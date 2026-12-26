/**
 * BuscaLogo — shell desktop único (Neutralino + daemon interno).
 *
 * O mesmo código serve dois produtos, escolhidos pelo applicationId do build:
 *   com.buscalogo.agent.desktop → Agent completo  (daemon buscalogo-agentd)
 *   com.buscalogo.dns.desktop   → BuscaLogo DNS   (daemon buscalogo-dnsd, só usa a rede)
 */

const PANEL_URL = "http://127.0.0.1:9970";
const API_STATUS = `${PANEL_URL}/api/status`;
const API_SHUTDOWN = `${PANEL_URL}/api/shutdown`;
const IS_DNS = typeof NL_APPID !== "undefined" && /\.dns\./.test(NL_APPID);
const APP_TITLE = IS_DNS ? "BuscaLogo DNS" : "BuscaLogo Agent";
const DAEMON_NAME = IS_DNS ? "buscalogo-dnsd" : "buscalogo-agentd";
const INSTALL_DIR = IS_DNS ? "/opt/buscalogo-dns" : "/opt/buscalogo";
const HOME_URL = "https://buscalogo.bl/";
const REGISTRY_URL = "https://registro.bl/";
const WIN_SERVICE = "BuscaLogoAgent";
const IS_WIN = typeof NL_OS !== "undefined" && NL_OS === "Windows";

/** Em instalações MSI/Windows o daemon é o serviço — não spawn/kill local. */
let useWindowsService = false;

function isNeuDevRun() {
  return Boolean(globalThis.NL_GINJECTED || globalThis.NL_CINJECTED);
}

let agentSpawned = false;
let agentProc = null;

function setStatus(msg) {
  const el = document.getElementById("status");
  if (el) el.textContent = msg;
}

function showError(msg) {
  const err = document.getElementById("error");
  const retry = document.getElementById("retry");
  if (err) {
    err.textContent = msg;
    err.hidden = false;
  }
  if (retry) retry.hidden = false;
  const spinner = document.querySelector(".spinner");
  if (spinner) spinner.style.display = "none";
}

function daemonCandidates() {
  const names = IS_WIN ? [`${DAEMON_NAME}.exe`, DAEMON_NAME] : [DAEMON_NAME];
  const dirs = [NL_PATH, `${NL_PATH}/..`, INSTALL_DIR];
  const out = [];
  for (const dir of dirs) {
    for (const name of names) {
      out.push(`${dir}/${name}`);
    }
  }
  return out;
}

async function resolveDaemonBinary() {
  for (const path of daemonCandidates()) {
    try {
      const info = await Neutralino.filesystem.getStats(path);
      if (info && !info.isDirectory) return path;
    } catch {
      // tenta próximo
    }
  }
  try {
    const checks = daemonCandidates().map((p) => `[ -x "${p}" ] && echo "${p}"`).join("; ");
    const r = await Neutralino.os.execCommand(`sh -c '${checks}; true'`);
    const line = (r.stdOut || "").trim().split("\n").find((l) => l.includes(DAEMON_NAME));
    if (line) return line.trim();
  } catch {
    // ignore
  }
  return null;
}

// Bandeja do BuscaLogo DNS: mostra se a pessoa está na rede e se o certificado está instalado.
// service=true: o daemon é o serviço do sistema (instalado pelo .deb) — fechar o app não o para.
let dnsTray = { head: "Iniciando…", cert: "Certificado: …", certOK: false, busy: false, service: false };
let lastTrayKey = "";

function trayMenuItems() {
  if (IS_DNS) {
    return [
      { id: "HEAD", text: dnsTray.head, isDisabled: true },
      { id: "CERT", text: dnsTray.cert, isDisabled: true },
      { id: "SEP", text: "-" },
      { id: "HOME", text: "Abrir o BuscaLogo" },
      { id: "PANEL", text: "Ver situação" },
      { id: "SEP2", text: "-" },
      {
        id: "INSTALL_CERT",
        text: dnsTray.busy ? "Instalando certificado…" : (dnsTray.certOK ? "Reinstalar certificado no sistema" : "Instalar certificado no sistema"),
        isDisabled: dnsTray.busy,
      },
      { id: "SEP3", text: "-" },
      { id: "QUIT", text: dnsTray.service ? "Fechar (a rede continua ativa)" : "Sair" },
    ];
  }
  const items = [
    { id: "PANEL", text: "Abrir painel" },
    { id: "BROWSER", text: "Abrir no navegador" },
    { id: "SEP", text: "-" },
  ];
  if (IS_WIN && useWindowsService) {
    items.push({ id: "START_SVC", text: "Iniciar serviço" });
    items.push({ id: "SEP2", text: "-" });
    items.push({ id: "QUIT", text: "Fechar janela" });
  } else {
    items.push({ id: "QUIT", text: "Sair" });
  }
  return items;
}

async function detectWindowsService() {
  if (!IS_WIN) return false;
  try {
    const r = await Neutralino.os.execCommand(
      `sc query ${WIN_SERVICE}`
    );
    const out = `${r.stdOut || ""}${r.stdErr || ""}`;
    if (/SERVICE_NAME:\s*BuscaLogoAgent/i.test(out) || /BuscaLogoAgent/i.test(out)) {
      return true;
    }
  } catch {
    // ignore
  }
  // Heurística: binário ao lado em Program Files
  try {
    const p = `${NL_PATH}/${DAEMON_NAME}.exe`;
    if (/Program Files/i.test(p) || /Program Files/i.test(NL_PATH || "")) {
      return true;
    }
  } catch {
    // ignore
  }
  return false;
}

async function startWindowsService() {
  setStatus("Iniciando serviço Windows…");
  try {
    await Neutralino.os.execCommand(`sc start ${WIN_SERVICE}`);
  } catch (e) {
    // sc falha se já estiver running — ok
    console.warn("sc start:", e);
  }
  const ok = await waitForAgent(60000);
  if (!ok) {
    showError(
      `Serviço ${WIN_SERVICE} não respondeu em ${PANEL_URL}. Abra serviços.msc ou rode o instalador MSI como Administrador.`
    );
    return false;
  }
  return true;
}

async function trayLog(msg, level = "INFO") {
  const line = `[systray] ${msg}`;
  console.log(line);
  try {
    await Neutralino.debug.log(line, level);
  } catch {
    // pode rodar antes do WebSocket estar pronto
  }
}

// Linux em produção (resources.neu): setTray só aceita paths do bundle (/resources/...).
// Caminhos absolutos (/opt/...) são ignorados — o Neutralino chama extractFile no manifest.
const TRAY_ICON = "/resources/icons/trayIcon.png";

async function setTray() {
  if (NL_MODE !== "window" || NL_OS === "Darwin") {
    await trayLog(`ignorado (mode=${NL_MODE}, os=${NL_OS})`);
    return;
  }

  try {
    const gdk = await Neutralino.os.getEnv("GDK_BACKEND");
    await trayLog(
      `GDK_BACKEND=${gdk || "(unset)"} icon=${TRAY_ICON} NL_PATH=${NL_PATH} NL_DATAPATH=${NL_DATAPATH}`
    );
  } catch {
    await trayLog(`início icon=${TRAY_ICON} NL_PATH=${NL_PATH} NL_DATAPATH=${NL_DATAPATH}`);
  }

  try {
    const s = await Neutralino.resources.getStats(TRAY_ICON);
    await trayLog(`${TRAY_ICON} → bundle OK (${s.size} bytes)`);
  } catch {
    await trayLog(`${TRAY_ICON} → ausente no resources.neu`, "WARN");
  }

  try {
    await Neutralino.os.setTray({ icon: TRAY_ICON, menuItems: trayMenuItems() });
    await trayLog(`OK — systray via ${TRAY_ICON}`);
  } catch (e) {
    await trayLog(`setTray falhou: ${e?.message || e}`, "ERROR");
  }
}

async function fetchJSON(url, opts = {}, ms = 2500) {
  const ctrl = new AbortController();
  const t = setTimeout(() => ctrl.abort(), ms);
  try {
    const r = await fetch(url, { ...opts, signal: ctrl.signal });
    return r.ok ? await r.json() : null;
  } catch {
    return null;
  } finally {
    clearTimeout(t);
  }
}

// Resume o estado da rede em uma linha (mesma regra da bandeja nativa do daemon).
function dnsHeadline(st, domains) {
  if (!st) return "Desconectado — serviço parado";
  const svc = st.services || {};
  const ygg = svc.yggdrasil?.state === "running";
  const dns = svc.coredns?.state === "running";
  const mesh = (svc.registry_gossip?.addrs || []).length > 0;
  if (!ygg) return "Desconectado — rede parada";
  if (!mesh) return "Conectando à rede…";
  if (!dns) return "Na rede, mas o DNS está parado";
  if (st.dns_mode !== "system") return "Na rede, mas o sistema não usa o DNS BuscaLogo";
  if (!domains) return "Conectado — sincronizando domínios…";
  return `Conectado — ${domains} domínios .bl/.lo`;
}

let trayTick = 0;
async function refreshDNSTray() {
  if (!IS_DNS || NL_OS === "Darwin") return;
  const st = await fetchJSON(API_STATUS);
  let domains = 0;
  if (st) {
    const reg = await fetchJSON(`${PANEL_URL}/api/registry`);
    domains = (reg?.domains || []).length;
  }
  dnsTray.head = dnsHeadline(st, domains);
  // O certificado é consultado como o usuário da sessão (o daemon pode ser um serviço root,
  // que não enxerga os navegadores de ninguém). Executa certutil: só a cada ~30s.
  if (!dnsTray.busy && trayTick % 6 === 0) {
    const ca = await daemonCLI("-trust-status");
    if (ca) applyTrustState(ca);
  }
  trayTick++;
  const key = JSON.stringify(dnsTray);
  if (key === lastTrayKey) return;
  lastTrayKey = key;
  try {
    await Neutralino.os.setTray({ icon: TRAY_ICON, menuItems: trayMenuItems() });
  } catch (e) {
    await trayLog(`atualizar bandeja: ${e?.message || e}`, "WARN");
  }
}

let daemonPath = null;

// Roda o daemon em modo linha de comando, como o usuário da sessão, e lê o JSON de resposta.
async function daemonCLI(flag) {
  if (!daemonPath) daemonPath = await resolveDaemonBinary();
  if (!daemonPath) return null;
  try {
    const r = await Neutralino.os.execCommand(`"${daemonPath}" ${flag}`);
    const line = (r.stdOut || "").trim().split("\n").pop();
    return JSON.parse(line);
  } catch {
    return null;
  }
}

function applyTrustState(ca) {
  dnsTray.certOK = Boolean(ca.system && ca.browsers);
  dnsTray.cert = dnsTray.certOK
    ? "Certificado: instalado"
    : (ca.system ? "Certificado: falta nos navegadores" : "Certificado: não instalado");
}

// Instala a rootCA nos navegadores/apps deste usuário — sem senha: a parte do sistema e o
// certutil já vêm do instalador. Roda a cada abertura do app (é rápido e idempotente).
async function ensureUserTrust() {
  const ca = await daemonCLI("-user-trust");
  if (ca) applyTrustState(ca);
  return ca;
}

async function installCertificate() {
  if (dnsTray.busy) return;
  dnsTray.busy = true;
  dnsTray.cert = "Certificado: instalando…";
  await refreshDNSTray();
  let ca = await ensureUserTrust();
  if (!ca?.system && !dnsTray.service) {
    // Uso portátil (sem instalador): a parte do sistema pede senha de administrador.
    await fetchJSON(`${PANEL_URL}/api/ca/install-trust`, { method: "POST" }, 180000);
    ca = await daemonCLI("-trust-status");
    if (ca) applyTrustState(ca);
  }
  dnsTray.busy = false;
  trayTick = 1; // estado acabou de ser lido
  await refreshDNSTray();
  const ok = Boolean(ca?.system && ca?.browsers);
  try {
    await Neutralino.os.showNotification(
      APP_TITLE,
      ok ? "Certificado instalado. Reinicie o navegador para valer."
         : "Não foi possível instalar o certificado em todos os lugares. Veja o painel (aba DNS)."
    );
  } catch {
    // notificação é opcional
  }
}

async function isAgentRunning() {
  try {
    const ctrl = new AbortController();
    const t = setTimeout(() => ctrl.abort(), 2000);
    const r = await fetch(API_STATUS, { signal: ctrl.signal });
    clearTimeout(t);
    return r.ok;
  } catch {
    return false;
  }
}

async function waitForAgent(maxMs = 45000) {
  const start = Date.now();
  while (Date.now() - start < maxMs) {
    if (await isAgentRunning()) return true;
    await new Promise((r) => setTimeout(r, 500));
  }
  return false;
}

async function startAgent() {
  if (await isAgentRunning()) {
    setStatus("Serviços ativos");
    return true;
  }

  if (useWindowsService) {
    return startWindowsService();
  }

  const binary = await resolveDaemonBinary();
  if (!binary) {
    showError(
      `${DAEMON_NAME} não encontrado. Reinstale o pacote ou rode make build na raiz do projeto.`
    );
    return false;
  }

  setStatus("Iniciando serviços…");
  try {
    const cwd = binary.includes("/") || binary.includes("\\")
      ? binary.replace(/[/\\][^/\\]+$/, "")
      : NL_PATH;
    const cmd = IS_WIN ? `"${binary}" --no-tray` : `${binary} --no-tray`;
    agentProc = await Neutralino.os.spawnProcess(cmd, { cwd });
    agentSpawned = true;
  } catch (e) {
    showError(`Falha ao iniciar: ${e.message || e}`);
    return false;
  }

  setStatus("Aguardando painel…");
  const ok = await waitForAgent();
  if (!ok) {
    showError("O painel não respondeu em http://127.0.0.1:9970.");
    return false;
  }
  return true;
}

async function openPanel() {
  setStatus("Abrindo painel…");
  const splash = document.getElementById("splash");
  const panel = document.getElementById("panel");
  if (panel) {
    panel.src = PANEL_URL;
    panel.hidden = false;
  }
  if (splash) splash.hidden = true;
}

async function boot() {
  document.getElementById("retry")?.addEventListener("click", () => {
    document.getElementById("error").hidden = true;
    document.getElementById("retry").hidden = true;
    document.querySelector(".spinner").style.display = "block";
    boot();
  });

  useWindowsService = await detectWindowsService();
  if (useWindowsService) {
    await trayLog("modo serviço Windows detectado");
    try {
      await Neutralino.os.setTray({ icon: TRAY_ICON, menuItems: trayMenuItems() });
    } catch {
      // tray já pode estar set
    }
  }

  const ok = await startAgent();
  if (ok) await openPanel();
}

function withTimeout(promise, ms) {
  return Promise.race([
    promise,
    new Promise((_, reject) => setTimeout(() => reject(new Error("timeout")), ms)),
  ]);
}

async function stopDaemon() {
  // BuscaLogo DNS instalado: o daemon é serviço do sistema e não foi iniciado por este app.
  // Fechar a janela/bandeja não pode derrubar o DNS do computador.
  if (IS_DNS && !agentSpawned) {
    await trayLog("fechando só a interface — serviço do sistema permanece");
    return;
  }

  // Instalação MSI: fechar a UI não para o serviço Windows.
  if (useWindowsService) {
    await trayLog("quit UI — serviço Windows permanece");
    return;
  }

  try {
    const ctrl = new AbortController();
    const t = setTimeout(() => ctrl.abort(), 2500);
    const r = await fetch(API_SHUTDOWN, { method: "POST", signal: ctrl.signal });
    clearTimeout(t);
    if (r.ok) {
      await new Promise((resolve) => setTimeout(resolve, 600));
      return;
    }
  } catch {
    // tenta fallbacks abaixo
  }

  if (agentSpawned && agentProc?.id != null) {
    try {
      await withTimeout(Neutralino.os.updateSpawnedProcess(agentProc.id, "exit"), 4000);
      return;
    } catch {
      // força kill pelo pid
    }
  }

  const pids = new Set();
  if (agentProc?.pid) pids.add(agentProc.pid);
  try {
    const procs = await Neutralino.os.getSpawnedProcesses();
    for (const p of procs) {
      if (p.pid) pids.add(p.pid);
    }
  } catch {
    // ignore
  }
  for (const pid of pids) {
    try {
      if (IS_WIN) {
        await Neutralino.os.execCommand(`taskkill /PID ${pid} /T /F`);
      } else {
        await Neutralino.os.execCommand(`kill -TERM ${pid} 2>/dev/null || true`);
      }
    } catch {
      // ignore
    }
  }
  if (!IS_WIN) {
    try {
      await Neutralino.os.execCommand(
        `pkill -TERM -f '${DAEMON_NAME}.*--no-tray' 2>/dev/null || true`
      );
    } catch {
      // ignore
    }
  }
}

async function shutdown() {
  try {
    await stopDaemon();
  } catch (e) {
    console.error("stopDaemon:", e);
  }
  try {
    await Neutralino.app.exit(0);
  } catch (e) {
    console.error("app.exit:", e);
    try {
      await Neutralino.app.killProcess();
    } catch {
      // ignore
    }
  }
}

async function onTrayMenuItemClicked(event) {
  const id = event?.detail?.id;
  if (!id) return;

  switch (id) {
    case "PANEL":
      await Neutralino.window.show();
      await Neutralino.window.focus();
      if (!(await isAgentRunning())) await startAgent();
      await openPanel();
      break;
    case "BROWSER":
      await Neutralino.os.open(PANEL_URL);
      break;
    case "HOME":
      await Neutralino.os.open(HOME_URL);
      break;
    case "INSTALL_CERT":
      await installCertificate();
      break;
    case "START_SVC":
      await startAgent();
      await openPanel();
      break;
    case "QUIT":
      await shutdown();
      break;
  }
}

async function onWindowClose() {
  await Neutralino.window.hide();
}

Neutralino.init();
Neutralino.events.on("trayMenuItemClicked", onTrayMenuItemClicked);
Neutralino.events.on("windowClose", onWindowClose);

// Painel roda em iframe (9970) — bridge para salvar arquivos via diálogo nativo.
window.addEventListener("message", async (ev) => {
  const origin = ev.origin || "";
  if (origin !== "http://127.0.0.1:9970" && origin !== "http://localhost:9970") return;
  const msg = ev.data;
  if (IS_DNS && msg?.type === "buscalogo-open-home") {
    // Endereço fixo: a página não escolhe o que abrir.
    await Neutralino.os.open(HOME_URL).catch(e => console.error("abrir BuscaLogo:", e));
    return;
  }
  if (msg?.type === "buscalogo-opens-registry?") {
    ev.source?.postMessage({ type: "buscalogo-opens-registry" }, origin);
    return;
  }
  if (msg?.type === "buscalogo-open-registry") {
    await Neutralino.os.open(REGISTRY_URL).catch(e => console.error("abrir registro.bl:", e));
    return;
  }
  if (!msg || msg.type !== "buscalogo:save-file" || !ev.source) return;

  const reply = (payload) => {
    try {
      ev.source.postMessage({ type: "buscalogo:save-file-result", requestId: msg.requestId, ...payload }, origin);
    } catch (e) {
      console.error("save-file reply:", e);
    }
  };

  try {
    let defaultPath = msg.filename || "buscalogo-backup.json";
    try {
      const downloads = await Neutralino.os.getPath("downloads");
      if (downloads) defaultPath = `${downloads}/${msg.filename || "buscalogo-backup.json"}`;
    } catch {
      // usa só o nome do arquivo
    }
    let path = await Neutralino.os.showSaveDialog("Salvar backup da conta BuscaLogo", {
      defaultPath,
      forceOverwrite: true,
      filters: [{ name: "JSON", extensions: ["json"] }],
    });
    if (!path) {
      reply({ ok: false, cancelled: true });
      return;
    }
    if (!/\.json$/i.test(path)) path += ".json";
    await Neutralino.filesystem.writeFile(path, typeof msg.content === "string" ? msg.content : JSON.stringify(msg.content, null, 2));
    reply({ ok: true, path });
  } catch (e) {
    reply({ ok: false, error: String(e?.message || e) });
  }
});

// Igual ao app Neutralino de referência: setTray síncrono logo após init (não no ready).
if (typeof NL_OS !== "undefined" && NL_OS !== "Darwin") {
  setTray();
}

Neutralino.events.on("ready", () => {
  document.title = APP_TITLE;
  const h1 = document.querySelector("#splash h1");
  if (h1) h1.textContent = APP_TITLE;
  const panel = document.getElementById("panel");
  if (panel) panel.title = APP_TITLE;
  if (IS_DNS) {
    // A janela nasce escondida (config) para o início automático no login ficar só na bandeja.
    const autostart = (typeof NL_ARGS !== "undefined" ? NL_ARGS : []).includes("--autostart");
    if (!autostart) Neutralino.window.show().catch(() => {});
    boot().then(async () => {
      dnsTray.service = !agentSpawned && (await isAgentRunning());
      await ensureUserTrust();
      trayTick = 1;
      refreshDNSTray();
    });
    // O BuscaLogo DNS não tem auto-update; a bandeja acompanha o estado da rede.
    setInterval(refreshDNSTray, 5000);
    return;
  }
  boot();
  setInterval(checkUpdateRestart, 5000);
});

async function checkUpdateRestart() {
  try {
    const ctrl = new AbortController();
    const t = setTimeout(() => ctrl.abort(), 2500);
    const r = await fetch(`${PANEL_URL}/api/update/status`, { signal: ctrl.signal });
    clearTimeout(t);
    if (!r.ok) return;
    const d = await r.json();
    if (!d.needs_restart) return;
    // Aguarda o novo daemon (reinício via script leva ~10s).
    for (let i = 0; i < 40; i++) {
      if (await isAgentRunning()) break;
      await new Promise((res) => setTimeout(res, 2000));
    }
    if (await isAgentRunning()) await relaunchApp();
  } catch {
    // painel pode estar reiniciando
  }
}

async function relaunchApp() {
  try {
    await fetch(`${PANEL_URL}/api/update/restart-app`, { method: "POST" });
  } catch {
    // ignore
  }
  // Daemon já foi reiniciado pelo .deb; só relança o shell Neutralino.
  await new Promise((r) => setTimeout(r, 2500));
  const launch = `${INSTALL_DIR}/launch.sh`;
  try {
    await Neutralino.os.execCommand(`nohup sh -c 'sleep 1; ${launch}' >/dev/null 2>&1 &`);
  } catch (e) {
    console.error("relaunch:", e);
  }
  try {
    await Neutralino.app.exit(0);
  } catch {
    try { await Neutralino.app.killProcess(); } catch { /* ignore */ }
  }
}
