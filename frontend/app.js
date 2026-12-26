const $ = (s) => document.querySelector(s);
const $$ = (s) => document.querySelectorAll(s);
const fmtUptime = (s) => {
  if (!s || s < 1) return "\u2014";
  const h = Math.floor(s/3600), m = Math.floor((s%3600)/60), sec = s%60;
  return h > 0 ? `${h}h ${m}m` : m > 0 ? `${m}m ${sec}s` : `${sec}s`;
};
const fmtBytes = (n) => {
  const v = Number(n);
  if (!Number.isFinite(v) || v < 0) return "\u2014";
  if (v < 1024) return `${Math.round(v)} B`;
  const u = ["KB", "MB", "GB", "TB"];
  let x = v / 1024;
  let i = 0;
  while (x >= 1024 && i < u.length - 1) { x /= 1024; i++; }
  return `${x < 10 ? x.toFixed(1) : Math.round(x)} ${u[i]}`;
};
const stateLabel = (st) => ({running:"rodando",stopped:"parado",starting:"iniciando",stopping:"parando",crashed:"caiu",disabled:"desabilitado"}[st] || st);

const logLines = [];
let logFilter = "";
let currentConfig = null;
let currentWebPort = 80;
let currentTLSPort = 0;
let currentDNSMode = "local";
let yggAddr = "";
let configDirty = false;
let p2pConfigDirty = false;
let updateBusy = false;
let updateDismissed = false;
let lastUpdateStatus = null;

/* Tab switching */
document.querySelectorAll(".tab").forEach(tab => {
  tab.addEventListener("click", () => {
    document.querySelectorAll(".tab").forEach(t => t.classList.remove("active"));
    document.querySelectorAll(".tab-panel").forEach(p => p.classList.remove("active"));
    tab.classList.add("active");
    const panel = document.getElementById("tab-" + tab.dataset.tab);
    if (panel) panel.classList.add("active");
    if (tab.dataset.tab === "scraper") {
      refreshScraperInfo();
      refreshScrapedSites();
    }
    if (tab.dataset.tab === "dashboard") {
      refreshExtensionInfo();
    }
    if (tab.dataset.tab === "profile") {
      refreshAccountInfo();
    }
    if (tab.dataset.tab === "logs") {
      renderLogView();
      refreshLogSources();
    }
    if (tab.dataset.tab === "sites") {
      renderSites();
      refreshCAStatus();
    }
  });
});

async function refreshCAStatus() {
  const hint = $("#ca-status-hint");
  const badge = $("#ca-badge");
  try {
    const r = await fetch("/api/ca/status");
    const j = await r.json();
    const trust = !!j.system_trust_installed;
    const browserTrust = !!j.browser_trust_installed;
    const appTrust = !!j.app_trust_installed;
    const mode = j.leaf_mode || "—";
    const caOK = mode === "ca";
    if (dnsProfileApplied && j.user_trust_external) {
      // Serviço do sistema: o app desktop instala a CA nos navegadores de cada usuário.
      if (badge) {
        badge.textContent = trust ? "Certificado instalado" : "Certificado pendente";
        badge.className = trust ? "badge green" : "badge";
      }
      if (hint) {
        hint.textContent = (trust ? "Raiz no sistema. " : "Raiz ainda não no sistema. ")
          + "Nos navegadores, o BuscaLogo DNS instala sozinho ao abrir (ou pelo ícone na bandeja).";
      }
      const install = $("#ca-install-trust");
      if (install) install.style.display = "none";
      return;
    }
    if (badge && dnsProfileApplied) {
      const ok = trust && browserTrust;
      badge.textContent = ok ? "Certificado instalado" : (trust ? "Falta nos navegadores" : "Certificado pendente");
      badge.className = ok ? "badge green" : "badge";
    } else if (badge) {
      if (caOK && trust && browserTrust && appTrust) {
        badge.textContent = "HTTPS CA ok";
        badge.className = "badge green";
      } else if (caOK && trust) {
        badge.textContent = "Leaf CA — instale nos apps";
        badge.className = "badge";
      } else if (caOK) {
        badge.textContent = "Leaf CA — instale raiz";
        badge.className = "badge";
      } else if (trust) {
        badge.textContent = "Self-signed — renovar";
        badge.className = "badge";
      } else {
        badge.textContent = "CA pendente";
        badge.className = "badge";
      }
    }
    if (hint && dnsProfileApplied && trust && browserTrust) {
      hint.textContent = "Os sites .bl e .lo abrem em HTTPS sem aviso. Se o navegador já estava aberto, feche e abra de novo.";
      hint.style.color = "";
    } else if (hint) {
      const parts = [];
      parts.push(trust ? "Raiz no SO." : "Raiz ainda não no SO.");
      parts.push(browserTrust
        ? `NSS navegadores (${(j.browser_profiles || []).length || "ok"}).`
        : "NSS navegadores pendente.");
      parts.push(appTrust ? "IDEs/CLIs (Cursor/VS Code/Trae/Node) ok." : "IDEs/CLIs pendente.");
      parts.push(`HTTPS mode=${mode}.`);
      if (j.leaf_issuer) parts.push(`Issuer: ${j.leaf_issuer}.`);
      if (Array.isArray(j.leaf_dns) && j.leaf_dns.length) parts.push(`SAN: ${j.leaf_dns.join(", ")}.`);
      if (j.tls_error) parts.push(`TLS: ${j.tls_error}`);
      hint.textContent = parts.join(" ");
      hint.style.color = caOK && trust && browserTrust && appTrust ? "" : "var(--amber)";
    }
  } catch (e) {
    if (hint) hint.textContent = "Não foi possível ler status da CA.";
  }
}

/* Toast */
function toast(msg, dur) {
  const el = $("#toast");
  el.textContent = msg;
  el.style.display = "block";
  clearTimeout(el._timer);
  el._timer = setTimeout(() => { el.style.display = "none"; }, dur || 2000);
}

/* Modal helpers */
function openModal(id) { $(`#${id}`).style.display = "flex"; }
function closeModal(id) { $(`#${id}`).style.display = "none"; }

document.querySelectorAll("[data-modal]").forEach(btn => {
  btn.addEventListener("click", () => closeModal(btn.dataset.modal));
});
document.querySelectorAll(".modal").forEach(m => {
  m.addEventListener("click", (e) => { if (e.target === m) m.style.display = "none"; });
});

/* Copy to clipboard */
async function copyText(text) {
  try {
    await navigator.clipboard.writeText(text);
    toast("Copiado!");
  } catch {
    toast("Erro ao copiar");
  }
}

function updateCard(id, st) {
  const card = $("#card-" + id);
  if (!card) return;
  const dot = card.querySelector(".dot");
  if (dot) dot.dataset.state = st.state;
  const stateEl = card.querySelector(".state");
  if (stateEl) stateEl.textContent = stateLabel(st.state);
  const pidEl = card.querySelector(".pid");
  if (pidEl) pidEl.textContent = st.pid || "\u2014";
  const uptimeEl = card.querySelector(".uptime");
  if (uptimeEl) uptimeEl.textContent = fmtUptime(st.uptime_seconds);
  const restartsEl = card.querySelector(".restarts");
  if (restartsEl) restartsEl.textContent = st.restart_count;
}

let lastSideInfoAt = 0;
let lastScraperPollAt = 0;
let lastUpdatePollAt = 0;
let scraperRefreshBusy = false;
let statusBusy = false;
let couchInfoBusy = false;
let logStream = null;
let logReconnectTimer = null;

async function fetchStatus() {
  if (statusBusy) return;
  statusBusy = true;
  try {
    const r = await fetch("/api/status");
    const d = await r.json();
    currentDNSMode = d.dns_mode || "local";
    $("#node-name").textContent = d.node.name || "BuscaLogo Node";
    $("#dns-badge").textContent = "DNS: " + (currentDNSMode === "system" ? "sistema :53" : "local :5333");
    updateCard("coredns", d.services.coredns);
    updateCard("yggdrasil", d.services.yggdrasil);
    if (d.services.scraper) updateCard("scraper", d.services.scraper);

    const sys = d.system;
    const isWin = (sys.platform || "").toLowerCase() === "windows";
    const couchCard = $("#card-couchdb");
    const sqliteCard = $("#card-sqlite");
    if (isWin) {
      if (couchCard) couchCard.style.display = "none";
      if (sqliteCard) sqliteCard.style.display = "";
      updateCard("couchdb", { state: "disabled" });
    } else {
      if (couchCard) couchCard.style.display = "";
      if (sqliteCard) sqliteCard.style.display = "none";
      updateCard("couchdb", d.services.couchdb);
    }

    const now = Date.now();
    if (now - lastSideInfoAt > 45000) {
      lastSideInfoAt = now;
      refreshYggdrasilInfo();
      if (isWin) refreshSqliteInfo();
      else refreshCouchInfo();
    }
    $("#sys-mode-badge").textContent = d.dns_mode === "system" ? "Modo B" : "Modo A";
    $("#dns-mode-badge").textContent = d.dns_mode === "system" ? "Sistema (:53)" : "Local (:5333)";

    currentConfig = d.config || {};
    if (!configDirty) fillConfig(d.config);
    renderSystrayWarning(d.systray);
    if (d.version) $("#version").textContent = `${d.profile === "dns" ? "BuscaLogo DNS" : "BuscaLogo Agent"} v${d.version}`;
    if (now - lastUpdatePollAt > 30000) {
      lastUpdatePollAt = now;
      refreshUpdateStatus();
    }
    if (d.web) {
      const w = d.web;
      currentWebPort = w.running ? (w.actual_port || w.port || 80) : (w.actual_port || w.port || 80);
      currentTLSPort = w.tls_running ? (w.tls_port || 443) : 0;
      const wBadge = $("#web-port-badge");
      const wBadge2 = $("#web-port-badge-2");
      const whint = $("#web-hint");
      const tlsHint = $("#web-tls-hint");
      const actual = w.actual_port || w.port || 80;
      const tlsPart = w.tls_running ? `+:${w.tls_port || 443}` : "";
      [wBadge, wBadge2].forEach(el => { if (el) el.textContent = w.running ? `:${actual}${tlsPart}` : "off"; });
      if (!w.running) {
        [wBadge, wBadge2].forEach(el => { if (el) { el.className = "badge warn"; } });
        whint.innerHTML = `<b>Servidor web parado.</b> ${escapeHtml(w.error || "Porta 80 indisponível.")} Use <b>Reiniciar web</b> ou «Ativar portas 80/443».`;
        whint.style.color = "var(--red)";
      } else if (actual === 80 && !w.fallback) {
        [wBadge, wBadge2].forEach(el => { if (el) { el.className = "badge ok"; } });
        whint.textContent = "HTTP :80 ativo — http://<host>.bl";
        whint.style.color = "";
      } else if (w.fallback) {
        [wBadge, wBadge2].forEach(el => { if (el) { el.className = "badge warn"; } });
        whint.innerHTML = `Porta 80 indisponível. HTTP na <b>${actual}</b>. Use <code>http://&lt;host&gt;.bl:${actual}</code>.`;
        whint.style.color = "var(--amber)";
      } else {
        [wBadge, wBadge2].forEach(el => { if (el) { el.className = "badge"; } });
        whint.textContent = `HTTP na porta ${actual}.`;
        whint.style.color = "";
      }
      if (tlsHint) {
        if (w.tls_running) {
          const mode = w.tls_mode || "self_signed";
          tlsHint.style.color = "";
          if (mode === "ca") {
            tlsHint.innerHTML = `HTTPS :${w.tls_port || 443} ativo com <b>CA BuscaLogo</b>. Instale a raiz abaixo para confiar em todos os .bl/.lo.`;
          } else if (mode === "self_signed") {
            tlsHint.innerHTML = `HTTPS :${w.tls_port || 443} ativo (certificado <b>self-signed</b> — registre o domínio e use Renovar, ou aguarde o registry).`;
          } else {
            tlsHint.innerHTML = `HTTPS :${w.tls_port || 443} ativo (mode=${escapeHtml(mode)}).`;
          }
        } else if (w.tls_error) {
          tlsHint.style.color = "var(--amber)";
          tlsHint.textContent = `HTTPS indisponível: ${w.tls_error}`;
        } else {
          tlsHint.textContent = "";
        }
      }
      refreshCAStatus();
      const btn = $("#web-enable-80");
      const restartBtn = $("#web-restart");
      const privOK = w.running && actual === 80 && !w.fallback && w.tls_running && (w.tls_port === 443);
      if (privOK) {
        btn.textContent = "Portas 80/443 ativas";
        btn.disabled = true;
        btn.classList.add("ok");
      } else {
        btn.textContent = "Ativar portas 80/443";
        btn.disabled = false;
        btn.classList.remove("ok");
      }
      if (restartBtn) restartBtn.disabled = false;
    }
    $("#api-badge").textContent = "online";
    $("#api-badge").className = "badge ok";
    $("#api-badge-2").textContent = "online";
    $("#api-badge-2").className = "badge ok";

    const autoStartEnabled = d.autostart === true;
    $("#autostart-enable").style.display = autoStartEnabled ? "none" : "inline-block";
    $("#autostart-disable").style.display = autoStartEnabled ? "inline-block" : "none";
    $("#autostart-status").textContent = autoStartEnabled ? "Status: ativo" : "Status: inativo";
    if (d.network) renderNetworkPorts(d.network);
  } catch (e) {
    $("#api-badge").textContent = "offline";
    $("#api-badge").className = "badge warn";
    $("#api-badge-2").textContent = "offline";
    $("#api-badge-2").className = "badge warn";
  } finally {
    statusBusy = false;
  }
}

function portStatusLabel(st) {
  switch (st) {
    case "ok": return "OK";
    case "firewall": return "Firewall?";
    case "localhost_only": return "Só local";
    case "not_listening": return "Fechada";
    case "unknown": return "—";
    default: return st || "—";
  }
}

function renderNetworkPorts(net) {
  const badge = $("#ports-badge");
  const list = $("#ports-list");
  const tip = $("#ports-firewall-tip");
  const hint = $("#ports-hint");
  if (!badge || !list) return;
  if (!net || !Array.isArray(net.ports)) {
    badge.textContent = "—";
    badge.className = "badge";
    return;
  }
  if (hint && /Windows/i.test(navigator.userAgent || "")) {
    hint.textContent = "Verifica gossip (4401), discover (4402), HTTP (:80) e HTTPS (:443) pelo IPv6 Ygg. Sem 443/80 abertos, o site .bl não abre de outros peers. No Windows, liberte as portas no Firewall (adaptador Yggdrasil).";
  }
  if (net.all_ok) {
    badge.textContent = "abertas";
    badge.className = "badge ok";
  } else {
    badge.textContent = (net.blocked && net.blocked.length) ? `${net.blocked.length} bloqueada(s)` : "atenção";
    badge.className = "badge warn";
  }
  list.innerHTML = net.ports.map(p => {
    const cls = p.ok ? "ok" : (p.status === "firewall" || p.status === "localhost_only" ? "warn" : "bad");
    let ygg = "";
    if (p.reachable_via_ygg) ygg = " · Ygg OK";
    else if (p.status === "firewall") ygg = " · Ygg falhou";
    return `<div class="port-row ${cls}">
      <div class="port-main"><b>:${p.port}/${p.proto}</b> ${escapeHtml(p.name)}
        <span class="badge ${p.ok ? "ok" : "warn"}">${portStatusLabel(p.status)}${ygg}</span>
      </div>
      <div class="port-sub muted">${escapeHtml(p.purpose)}</div>
      ${p.hint ? `<div class="port-hint">${escapeHtml(p.hint)}</div>` : ""}
    </div>`;
  }).join("");
  if (tip) {
    if (net.firewall_tip && !net.all_ok) {
      tip.style.display = "block";
      tip.textContent = net.firewall_tip;
    } else {
      tip.style.display = "none";
      tip.textContent = "";
    }
  }
}

async function refreshNetworkPorts() {
  const btn = $("#ports-refresh");
  if (btn) { btn.disabled = true; btn.textContent = "Verificando…"; }
  try {
    const r = await fetch("/api/network/ports");
    const d = await r.json();
    if (d.network) renderNetworkPorts(d.network);
  } catch (_) { /* ignore */ }
  finally {
    if (btn) { btn.disabled = false; btn.textContent = "Verificar de novo"; }
  }
}

// Cliente só-DNS: quem usa é o usuário final, então a aba fala em "funciona ou não"
// e esconde o que só interessa a quem administra um nó.
function simplifyDNSTab(d, win) {
  const on = d.dns_mode === "system";
  const running = d.coredns_status?.state === "running";
  $("#dns-status-mode").textContent = on ? "Todo o computador" : "Desligado";
  $("#dns-enable").textContent = "Ativar neste computador";
  $("#dns-disable").textContent = "Desativar";
  $("#dns-hint").textContent = !on
    ? "Desativado: os sites .bl e .lo não abrem neste computador."
    : running
      ? "Os sites .bl e .lo abrem em qualquer navegador. O resto da internet continua usando o seu DNS normal."
      : "O DNS BuscaLogo está parado. Tentando iniciar de novo…";
  if (!win) return;
  // No Windows só .bl/.lo chegam ao resolver (sem upstreams), que roda no próprio serviço.
  for (const sel of ["#dns-upstreams", "#dns-corefile"]) {
    const box = $(sel)?.closest("details");
    if (box) box.style.display = "none";
  }
  const priv = $("#ygg-priv")?.closest(".card");
  if (priv) priv.style.display = "none";
  $("#dns-sys-port53").textContent = running ? "em uso pelo BuscaLogo" : "—";
}

async function fetchDNSStatus() {
  try {
    const r = await fetch("/api/dns/status");
    const d = await r.json();

    $("#dns-status-mode").textContent = d.dns_mode === "system" ? "Sistema (:53)" : "Local (:5333)";
    $("#dns-status-listen").textContent = `${d.listen || "127.0.0.1"}:${d.port || 5333}`;
    const cs = d.coredns_status || {};
    $("#dns-status-state").textContent = stateLabel(cs.state || "stopped");
    $("#dns-status-pid").textContent = cs.pid || "\u2014";
    $("#dns-status-uptime").textContent = fmtUptime(cs.uptime_seconds);
    $("#dns-status-restarts").textContent = cs.restart_count ?? "\u2014";

    // Upstreams
    const upEl = $("#dns-upstreams");
    const upList = d.upstream || [];
    upEl.innerHTML = upList.length
      ? upList.map(u => upstreamItem(u)).join("")
      : '<div class="muted">Nenhum upstream configurado.</div>';

    // Yggdns
    const yggBlock = $("#dns-yggdns");
    const yggList = $("#dns-yggdns-list");
    if (d.yggdns_enabled && Array.isArray(d.yggdns) && d.yggdns.length > 0) {
      yggBlock.style.display = "block";
      yggList.innerHTML = d.yggdns.map(u => `<div style="padding:2px 0">\u2022 ${escapeHtml(u)}</div>`).join("");
    } else {
      yggBlock.style.display = "none";
    }

    // TLDs
    $("#dns-tlds").textContent = (d.search_domains || []).join(", ") || "\u2014";

    // System info
    const sys = d.system || {};
    const win = (sys.platform || "").toLowerCase() === "windows";
    $("#dns-sys-port53").innerHTML = sys.port_53_loopback_free
      ? '<span style="color:var(--green)">livre \u2713</span>'
      : '<span style="color:var(--red)">ocupado</span>';
    if (win) {
      $("#dns-sys-resolved").textContent = "NRPT";
      $("#dns-sys-resolv").textContent = sys.nrpt_configured ? "regras .bl ok" : "sem regras";
      $("#dns-sys-nm").textContent = "n/a";
      $("#dns-sys-setcap").innerHTML = sys.admin_available
        ? '<span style="color:var(--green)">Admin</span>'
        : '<span style="color:var(--red)">sem Admin</span>';
    } else {
      $("#dns-sys-resolved").textContent = sys.has_systemd_resolved ? (sys.resolved_stub_active ? "stub ativo" : "ativo (foreign)") : "n\u00e3o";
      $("#dns-sys-resolv").textContent = sys.resolv_conf_mode || "\u2014";
      $("#dns-sys-nm").textContent = sys.has_network_manager ? "sim" : "n\u00e3o";
      $("#dns-sys-setcap").innerHTML = sys.setcap_available ? '<span style="color:var(--green)">dispon\u00edvel</span>' : '<span style="color:var(--red)">indispon\u00edvel</span>';
    }
    $("#dns-sys-uses").innerHTML = sys.uses_buscalogo_dns ? '<span style="color:var(--green)">sim</span>' : "n\u00e3o";

    // Corefile
    $("#dns-corefile").textContent = d.corefile || "# Corefile n\u00e3o encontrado";

    // Hint
    const hint = $("#dns-hint");
    if (d.dns_mode === "local") {
      hint.textContent = win
        ? "Modo A: CoreDNS em 127.0.0.1:5333. Ative o Modo B (como Administrador) para o Windows resolver *.bl/*.lo via NRPT + :53."
        : "Modo A: coredns em 127.0.0.1:5333 (sem root). Ative o Modo B para resolver .bl/.lo em todo o sistema via :53.";
    } else {
      hint.textContent = win
        ? "Modo B ativo: CoreDNS em 127.0.0.1:53 + NRPT (.bl/.lo \u2192 127.0.0.1). Teste: nslookup algo.bl 127.0.0.1"
        : "Modo B ativo: coredns em 127.0.0.1:53 + resolvedor integrado. Revers\u00edvel a qualquer momento.";
    }
    if (dnsProfileApplied) simplifyDNSTab(d, win);
    $("#dns-enable").disabled = d.dns_mode === "system";
    $("#dns-disable").disabled = d.dns_mode !== "system";

    // External listen / Yggdrasil DNS
    const extBtn = $("#dns-external");
    const ext = d.external_listen === true;
    if (ext) {
      extBtn.textContent = "Fechar para rede externa";
      extBtn.className = "btn red";
    } else {
      extBtn.textContent = "Abrir para rede Yggdrasil";
      extBtn.className = "btn";
    }

    const yggRow = $("#dns-ygg-addr-row");
    const yggAddr = $("#dns-ygg-addr");
    if (ext && d.ygg_ip) {
      const dnsAddr = `[${d.ygg_ip}]:${d.port || 5333}`;
      yggAddr.textContent = dnsAddr;
      yggRow.style.display = "flex";
    } else {
      yggRow.style.display = "none";
    }
  } catch (e) {
    // DNS tab not critical, silently handle
  }
}

async function doAutostart(enable) {
  const btn = enable ? $("#autostart-enable") : $("#autostart-disable");
  const orig = btn.textContent;
  btn.disabled = true;
  btn.textContent = "aplicando...";
  try {
    const r = await fetch(`/api/autostart/${enable ? "enable" : "disable"}`, { method: "POST" });
    btn.textContent = r.ok ? "feito \u2713" : "erro \u2717";
    btn.style.color = r.ok ? "var(--green)" : "var(--red)";
  } catch {
    btn.textContent = "erro \u2717";
    btn.style.color = "var(--red)";
  }
  setTimeout(() => {
    btn.textContent = orig;
    btn.style.color = "";
    btn.disabled = false;
    fetchStatus();
  }, 2000);
}

function markConfigDirty() {
  configDirty = true;
}

function fillConfig(c) {
  if (!c) return;
  $("#cfg-node-name").value = c.node?.name || "";
  $("#cfg-ygg-mode").value = c.yggdrasil?.mode || "own";
  $("#cfg-ygg-ext").value = c.yggdrasil?.external_binary || "";
  $("#cfg-ygg-peers").value = (c.yggdrasil?.peers || []).join("\n");
  $("#cfg-dns-upstream").value = (c.dns?.upstream || []).join(", ");
  $("#cfg-dns-tlds").value = (c.dns?.search_domains || []).join(", ");
  $("#cfg-scraper-enabled").checked = c.scraper?.enabled === true;
  $("#cfg-scraper-concurrent").value = c.scraper?.max_concurrent || 3;
  $("#cfg-scraper-depth").value = c.scraper?.max_depth || 3;
  $("#cfg-scraper-schedule").value = c.scraper?.default_schedule_days ?? 7;
}

function markP2PConfigDirty() {
  p2pConfigDirty = true;
}

function applyP2PConfigToUI(d) {
  const p = d.p2p || {};
  const pathEl = $("#p2p-config-path");
  const yamlEl = $("#p2p-config-yaml");
  const enabledEl = $("#p2p-simple-enabled");
  const urlsEl = $("#p2p-simple-urls");
  const maxEl = $("#p2p-simple-max-results");
  if (pathEl) {
    pathEl.textContent = d.path ? `${d.path} (seção p2p)` : "config.yaml (seção p2p)";
  }
  if (yamlEl && d.yaml != null) yamlEl.value = d.yaml;
  if (enabledEl) enabledEl.checked = p.enabled === true;
  if (urlsEl) urlsEl.value = (p.signaling_urls || []).join("\n");
  if (maxEl) maxEl.value = p.max_results_per_query > 0 ? p.max_results_per_query : 50;
}

async function loadP2PConfig(force) {
  if (p2pConfigDirty && !force) return;
  try {
    const r = await fetch("/api/p2p/config");
    const d = await r.json();
    if (!r.ok || !d.ok) return;
    applyP2PConfigToUI(d);
    if (force) p2pConfigDirty = false;
  } catch {
    // ignore
  }
}

function readP2PSimpleForm() {
  const urls = ($("#p2p-simple-urls")?.value || "")
    .split("\n").map(s => s.trim()).filter(Boolean);
  const max = parseInt($("#p2p-simple-max-results")?.value, 10) || 50;
  return {
    enabled: $("#p2p-simple-enabled")?.checked === true,
    signaling_urls: urls,
    max_results_per_query: Math.min(200, Math.max(1, max)),
  };
}

async function saveP2PConfigResponse(r, btn, origLabel) {
  const d = await r.json();
  if (!r.ok || !d.ok) throw new Error(d.error || "falha ao salvar");
  p2pConfigDirty = false;
  applyP2PConfigToUI(d);
  toast(d.message || "Configuração signaling salva");
  setTimeout(refreshScraperInfo, 600);
  if (btn) { btn.disabled = false; btn.textContent = origLabel; }
}

async function saveP2PConfigSimple() {
  const btn = $("#p2p-cfg-save-simple");
  const orig = btn?.textContent || "Salvar";
  if (btn) { btn.disabled = true; btn.textContent = "salvando…"; }
  try {
    const p2p = readP2PSimpleForm();
    if (p2p.enabled && p2p.signaling_urls.length === 0) {
      throw new Error("informe ao menos um servidor de signaling");
    }
    const r = await fetch("/api/p2p/config", {
      method: "PUT",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ p2p }),
    });
    await saveP2PConfigResponse(r, btn, orig);
  } catch (e) {
    toast("Erro: " + (e.message || e), 4000);
    if (btn) { btn.disabled = false; btn.textContent = orig; }
  }
}

async function saveP2PConfigAdvanced() {
  const yamlEl = $("#p2p-config-yaml");
  const btn = $("#p2p-cfg-save-advanced");
  if (!yamlEl) return;
  if (!confirm("Salvar o YAML manualmente? Um erro de sintaxe pode impedir o P2P de funcionar.")) return;
  const orig = btn?.textContent || "Salvar YAML";
  if (btn) { btn.disabled = true; btn.textContent = "salvando…"; }
  try {
    const r = await fetch("/api/p2p/config", {
      method: "PUT",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ yaml: yamlEl.value }),
    });
    await saveP2PConfigResponse(r, btn, orig);
  } catch (e) {
    toast("Erro: " + (e.message || e), 4000);
    if (btn) { btn.disabled = false; btn.textContent = orig; }
  }
}

async function resetP2PConfig() {
  if (!confirm("Restaurar a configuração P2P ao padrão?\n\n• Conectar: ativado\n• Signaling: wss://api.buscalogo.com\n• Máx. resultados: 50")) return;
  const btn = $("#p2p-cfg-reset");
  const orig = btn?.textContent || "Restaurar padrão";
  if (btn) { btn.disabled = true; btn.textContent = "restaurando…"; }
  try {
    const r = await fetch("/api/p2p/config/reset", { method: "POST" });
    await saveP2PConfigResponse(r, btn, orig);
  } catch (e) {
    toast("Erro: " + (e.message || e), 4000);
    if (btn) { btn.disabled = false; btn.textContent = orig; }
  }
}

function renderSystrayWarning(info) {
  const banner = $("#systray-warning");
  if (!banner) return;
  if (!info || info.ok) {
    banner.style.display = "none";
    return;
  }
  banner.style.display = "flex";
  $("#systray-msg").textContent = info.warning || "ambiente sem suporte";
  $("#systray-help").textContent = info.details || "";
}

async function regenerateCouchPassword() {
  if (!confirm("Gerar nova senha do CouchDB? O banco ser\u00e1 reiniciado e conex\u00f5es ativas precisar\u00e3o da nova credencial.")) return;
  const btn = $("#couch-regen-pass");
  if (btn) btn.disabled = true;
  try {
    const r = await fetch("/api/couchdb/regenerate-password", { method: "POST" });
    const d = await r.json();
    if (!r.ok || !d.ok) throw new Error(d.error || "falha ao regenerar senha");
    const passEl = $("#couch-admin-pass");
    const userEl = $("#couch-admin-user");
    if (userEl) userEl.textContent = d.admin_user || "\u2014";
    // Só aqui a senha aparece: as rotas de consulta não a devolvem mais.
    if (passEl) {
      passEl.textContent = d.admin_password || "\u2014";
      passEl.dataset.secret = d.admin_password || "";
    }
    const copyBtn = $("#couch-copy-pass");
    if (copyBtn) copyBtn.style.display = d.admin_password ? "" : "none";
    toast("Nova senha gerada! Copie agora: ela só aparece desta vez.", 5000);
    fetchStatus();
    refreshCouchInfo();
  } catch (e) {
    toast("Erro: " + (e.message || e), 4000);
  } finally {
    if (btn) btn.disabled = false;
  }
}

async function refreshScraperInfo() {
  if (scraperRefreshBusy) return;
  if (document.visibilityState === "hidden") return;
  scraperRefreshBusy = true;
  const ctrl = new AbortController();
  const abortTimer = setTimeout(() => ctrl.abort(), 8000);
  try {
    const [infoR, statsR, tasksR, resultsR, p2pR] = await Promise.all([
      fetch("/api/scraper/info", { signal: ctrl.signal }),
      fetch("/api/scraper/stats", { signal: ctrl.signal }),
      fetch("/api/scraper/tasks", { signal: ctrl.signal }),
      fetch("/api/scraper/results?limit=10", { signal: ctrl.signal }),
      fetch("/api/p2p/status", { signal: ctrl.signal }),
    ]);
    clearTimeout(abortTimer);
    const info = (await infoR.json()).info || {};
    const stats = (await statsR.json()).data || {};
    const tasks = (await tasksR.json()).data || {};
    const results = (await resultsR.json()).data || [];

    const queueEl = $("#scraper-queue");
    const processedEl = $("#scraper-processed");
    const dbEl = $("#scraper-couch-mode");
    if (dbEl) {
      const st = info.storage || {};
      if ((info.backend || st.backend) === "sqlite") {
        dbEl.textContent = st.path ? `SQLite · ${st.path}` : "SQLite";
      } else if (st.file_size != null) {
        dbEl.textContent = `${info.host_prefix || "bl_scraping_"}*`;
      } else {
        dbEl.textContent = info.database ? `CouchDB / ${info.database}` : "CouchDB";
      }
    }
    const storageEl = $("#scraper-storage-size");
    if (storageEl) {
      const st = info.storage || {};
      if (st.file_size != null) {
        const parts = [`${fmtBytes(st.file_size)} · ${st.doc_count ?? 0} docs`];
        if (st.legacy_docs > 0) parts.push(`legado ${fmtBytes(st.legacy_bytes)}`);
        storageEl.textContent = parts.join(" · ");
      } else {
        storageEl.textContent = "\u2014";
      }
    }
    const q = stats.queues || {};
    const queued = (q.high || 0) + (q.normal || 0) + (q.low || 0) + (q.discovered || 0);
    if (queueEl) queueEl.textContent = info.running ? `${queued} na fila, ${stats.active || 0} ativa(s)` : "parado";
    if (processedEl) processedEl.textContent = stats.metrics?.total_processed ?? "0";

    const activeEl = $("#scraper-active-count");
    const queuedEl = $("#scraper-queued-count");
    if (activeEl) activeEl.textContent = stats.active ?? (tasks.active || []).length;
    if (queuedEl) queuedEl.textContent = queued;
    const successEl = $("#scraper-success-count");
    const failedEl = $("#scraper-failed-count");
    const linksEl = $("#scraper-links-count");
    const avgEl = $("#scraper-avg-time");
    const m = stats.metrics || {};
    if (successEl) successEl.textContent = m.successful ?? 0;
    if (failedEl) failedEl.textContent = m.failed ?? 0;
    if (linksEl) linksEl.textContent = m.links_discovered ?? 0;
    if (avgEl) {
      const ms = m.avg_processing_time_ms;
      avgEl.textContent = ms > 0 ? `${Math.round(ms)} ms` : "—";
    }

    const listEl = $("#scraper-results");
    if (listEl) {
      if (!results.length) {
        listEl.innerHTML = '<span class="muted">Nenhum resultado ainda.</span>';
      } else {
        listEl.innerHTML = results.map(r => {
          const title = escapeHtml(r.title || r.url || r._id || "?");
          const host = escapeHtml(r.hostname || "");
          const id = escapeHtml(r._id || "");
          return `<div class="scraper-result-row"><a href="${escapeHtml(r.url || "#")}" target="_blank" rel="noopener">${title}</a><span class="muted">${host}</span><button type="button" class="btn slim red scraper-del-doc" data-doc-id="${id}" title="Remover página">×</button></div>`;
        }).join("");
      }
    }

    // Sites NÃO são recarregados aqui — só sob demanda (evita travar a UI).

    try {
      const p2p = await p2pR.json();
      const st = p2p.stats || {};
      const dot = $("#p2p-dot");
      const connEl = $("#p2p-connected");
      const detailEl = $("#p2p-status-detail");
      const enabled = st.enabled === true || p2p.config?.enabled === true;
      const running = st.running === true;
      if (dot) {
        if (p2p.connected) dot.dataset.state = "running";
        else if (!enabled) dot.dataset.state = "stopped";
        else if (running) dot.dataset.state = "starting";
        else dot.dataset.state = "stopped";
      }
      if (connEl) {
        connEl.textContent = p2p.connected
          ? `${st.connected_count || 1}/${st.total_signalings || "?"} conectado(s)`
          : (st.message || p2p.message || "desconectado");
        connEl.style.color = p2p.connected ? "var(--green)" : (!enabled ? "var(--muted)" : "var(--amber)");
      }
      if ($("#p2p-peer-id")) $("#p2p-peer-id").textContent = st.peer_id || "—";
      if ($("#p2p-queries")) $("#p2p-queries").textContent = st.queries_responded ?? 0;
      if ($("#p2p-results-sent")) $("#p2p-results-sent").textContent = st.total_results_sent ?? 0;
      if (detailEl) {
        const lines = [];
        if (st.start_error) lines.push(st.start_error);
        for (const sig of st.signalings || []) {
          if (sig.state === "connected") {
            lines.push(`${sig.url}: conectado`);
          } else if (sig.last_error) {
            lines.push(`${sig.url}: ${sig.last_error}`);
          } else if (sig.state === "connecting" || sig.state === "reconnecting") {
            lines.push(`${sig.url}: reconectando…`);
          } else if (sig.state === "error") {
            lines.push(`${sig.url}: falha na conexão`);
          }
        }
        if (!enabled && !lines.length) {
          lines.push("P2P desabilitado — ative em Configuração signaling abaixo e salve.");
        }
        if (enabled && !running && !lines.length) {
          lines.push("Serviço P2P parado — clique em Reconectar P2P ou salve a configuração.");
        }
        if (lines.length) {
          detailEl.style.display = "block";
          detailEl.innerHTML = lines.map(l => `<div>${escapeHtml(l)}</div>`).join("");
        } else {
          detailEl.style.display = "none";
          detailEl.innerHTML = "";
        }
      }
    } catch {
      // ignore p2p status errors
    }
  } catch {
    const queueEl = $("#scraper-queue");
    if (queueEl) queueEl.textContent = "erro";
    const sitesEl = $("#scraper-sites");
    if (sitesEl && /Carregando/i.test(sitesEl.textContent || "")) {
      sitesEl.innerHTML = '<span class="muted">Falha ao carregar painel do scraper.</span>';
    }
  } finally {
    clearTimeout(abortTimer);
    scraperRefreshBusy = false;
  }
}

let scrapedSitesLoading = false;
async function refreshScrapedSites() {
  const sitesEl = $("#scraper-sites");
  if (!sitesEl) return;
  if (scrapedSitesLoading) return;
  scrapedSitesLoading = true;
  sitesEl.innerHTML = '<span class="muted">Carregando sites…</span>';
  try {
    const ctrl = new AbortController();
    const t = setTimeout(() => ctrl.abort(), 60000);
    const r = await fetch("/api/scraper/sites", { signal: ctrl.signal });
    clearTimeout(t);
    const j = await r.json();
    if (!r.ok || j.success === false) {
      throw new Error(j.error || j.message || `HTTP ${r.status}`);
    }
    const sites = j.data || [];
    if (!sites.length) {
      sitesEl.innerHTML = '<span class="muted">Nenhum site indexado ainda.</span>';
    } else {
      sitesEl.innerHTML = sites.map(s => {
        const host = escapeHtml(s.hostname || "");
        const count = s.count ?? 0;
        const size = s.size_bytes != null ? fmtBytes(s.size_bytes) : "";
        const db = escapeHtml(s.database || "");
        if (s.legacy) {
          return `<div class="scraper-site-row scraper-site-legacy">
            <div class="scraper-site-meta">
              <strong class="mono">${host}</strong>
              <span class="muted">${count} doc(s)${size ? " · " + size : ""} · <code>${db}</code></span>
            </div>
            <button type="button" class="btn slim red scraper-del-legacy" title="Apaga o banco legado inteiro">Apagar legado</button>
          </div>`;
        }
        return `<div class="scraper-site-row">
          <div class="scraper-site-meta">
            <strong class="mono">${host}</strong>
            <span class="muted">${count} página(s)${size ? " · " + size : ""}</span>
          </div>
          <button type="button" class="btn slim red scraper-del-site" data-hostname="${host}">Remover</button>
        </div>`;
      }).join("");
    }
  } catch (e) {
    const msg = e.name === "AbortError" ? "tempo esgotado" : (e.message || e);
    sitesEl.innerHTML = `<span class="muted">Erro ao listar sites: ${escapeHtml(String(msg))}</span>`;
  } finally {
    scrapedSitesLoading = false;
  }
}

async function addScraperURL() {
  const url = $("#scraper-url-input")?.value?.trim();
  if (!url) { toast("Informe uma URL"); return; }
  const priority = $("#scraper-priority")?.value || "normal";
  const btn = $("#scraper-add-url");
  if (btn) btn.disabled = true;
  try {
    const r = await fetch("/api/scraper/tasks", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ url, priority }),
    });
    const d = await r.json();
    if (!r.ok || !d.success) throw new Error(d.error || d.message || "falha");
    toast("URL enfileirada!");
    $("#scraper-url-input").value = "";
    refreshScraperInfo();
    fetchStatus();
  } catch (e) {
    toast("Erro: " + (e.message || e), 4000);
  } finally {
    if (btn) btn.disabled = false;
  }
}

async function clearScraperQueue() {
  if (!confirm("Limpar todas as tarefas na fila?")) return;
  try {
    const r = await fetch("/api/scraper/clear", { method: "POST" });
    const d = await r.json();
    if (!r.ok || !d.success) throw new Error(d.error || "falha");
    toast("Fila limpa");
    refreshScraperInfo();
  } catch (e) {
    toast("Erro: " + (e.message || e), 4000);
  }
}

async function deleteScrapedSite(hostname) {
  hostname = (hostname || "").trim();
  if (!hostname) return;
  if (!confirm(`Remover ${hostname} e tudo relacionado?\n\n• database bl_scraping_* deste host\n• itens na fila\n• marcas de “já processado”`)) {
    return;
  }
  try {
    const r = await fetch("/api/scraper/sites/" + encodeURIComponent(hostname), {
      method: "DELETE",
    });
    const d = await r.json();
    if (!r.ok || !d.success) throw new Error(d.error || d.message || "falha");
    toast(d.message || "Site removido", 3500);
    refreshScrapedSites();
    refreshScraperInfo();
  } catch (e) {
    toast("Erro: " + (e.message || e), 4000);
  }
}

async function deleteLegacyScrapingDB() {
  if (!confirm("Apagar o banco LEGADO buscalogo_scraping inteiro?\n\nIsso remove todas as páginas do monólito antigo (pode ser vários GB).\nNovos scrapes já usam um DB por site e não são afetados.\n\nEspaço em disco pode exigir compactação no CouchDB/Fauxton.")) {
    return;
  }
  if (!confirm("Confirma apagar buscalogo_scraping? Esta ação não tem undo.")) return;
  try {
    const r = await fetch("/api/scraper/legacy", { method: "DELETE" });
    const d = await r.json();
    if (!r.ok || !d.success) throw new Error(d.error || d.message || "falha");
    toast(d.message || "Legado removido", 5000);
    refreshScrapedSites();
    refreshScraperInfo();
    refreshCouchInfo();
  } catch (e) {
    toast("Erro: " + (e.message || e), 4000);
  }
}

async function deleteScraperDoc(docId) {
  docId = (docId || "").trim();
  if (!docId) return;
  if (!confirm("Remover esta página do índice?")) return;
  try {
    const r = await fetch("/api/scraper/results/" + encodeURIComponent(docId), {
      method: "DELETE",
    });
    const d = await r.json();
    if (!r.ok || !d.success) throw new Error(d.error || d.message || "falha");
    toast("Página removida");
    refreshScraperInfo();
  } catch (e) {
    toast("Erro: " + (e.message || e), 4000);
  }
}

function showAccountMsg(msg, isErr) {
  const el = $("#account-msg");
  if (!el) return;
  el.style.display = msg ? "block" : "none";
  el.textContent = msg || "";
  el.style.color = isErr ? "var(--red)" : "";
}

function showSetupMsg(msg, isErr) {
  const el = $("#setup-msg");
  if (!el) return;
  el.style.display = msg ? "block" : "none";
  el.textContent = msg || "";
  el.style.color = isErr ? "var(--red)" : "";
}

function showGateLoginMsg(msg, isErr) {
  const el = $("#gate-login-msg");
  if (!el) return;
  el.style.display = msg ? "block" : "none";
  el.textContent = msg || "";
  el.style.color = isErr ? "var(--red)" : "";
}

function setSetupGate(locked, mode) {
  const gate = $("#setup-gate");
  if (!gate) return;
  document.body.classList.toggle("setup-locked", !!locked);
  gate.style.display = locked ? "flex" : "none";
  gate.setAttribute("aria-hidden", locked ? "false" : "true");
  const reg = $("#setup-panel-register");
  const login = $("#setup-panel-login");
  const wait = $("#setup-panel-wait");
  if (wait) wait.style.display = locked && mode === "wait" ? "block" : "none";
  if (reg) reg.style.display = locked && mode === "register" ? "block" : "none";
  if (login) login.style.display = locked && mode === "login" ? "block" : "none";
}

// Perfil só-DNS (buscalogo-dns): sem conta, sem abas de contribuição/hospedagem.
let dnsProfileApplied = false;
// ---- Tela única do BuscaLogo DNS ----
// Fala só o que a pessoa precisa saber: está funcionando? o que eu faço?
let dnsHomeFixing = false;

function dnsHomeView(st, ygg, ca) {
  if (!st) {
    return ["off", "O BuscaLogo está parado", "Clique em consertar. Se não resolver, reinicie o computador."];
  }
  const svc = st.services || {};
  if (st.dns_mode !== "system") {
    return ["off", "O BuscaLogo está desligado", "Clique em consertar para voltar a abrir os sites da rede."];
  }
  if (ca && !ca.system_trust_installed) {
    return ["off", "Falta um ajuste", "Clique em consertar para os sites abrirem sem aviso de segurança."];
  }
  if (svc.yggdrasil?.state !== "running" || svc.coredns?.state !== "running") {
    return ["off", "A conexão parou", "Estamos tentando de novo. Se demorar, clique em consertar."];
  }
  const online = (ygg?.info?.peers || []).some(p => p.uptime > 0);
  if (!online) {
    return ["wait", "Conectando…", "Se demorar mais de um minuto, veja se a sua internet está funcionando."];
  }
  if (!(svc.registry_gossip?.addrs || []).length) {
    return ["wait", "Conectando…", "Isso leva poucos segundos."];
  }
  return ["ok", "Tudo funcionando", "Você já pode abrir os sites da rede BuscaLogo no seu navegador."];
}

let dnsHomeVersion = "";
let dnsUpdatingUntil = 0;

async function refreshDNSHome() {
  if (dnsHomeFixing) return;
  const get = url => fetch(url).then(r => (r.ok ? r.json() : null)).catch(() => null);
  const [st, ygg, ca] = await Promise.all([get("/api/status"), get("/api/yggdrasil/info"), get("/api/ca/status")]);
  if (dnsHomeFixing) return;
  if (st?.version) {
    // O programa se atualizou com a janela aberta: carrega o painel da versão nova.
    if (dnsHomeVersion && dnsHomeVersion !== st.version) return location.reload();
    dnsHomeVersion = st.version;
  }
  const upd = await refreshDNSUpdate();
  if (upd?.state === "installing") dnsUpdatingUntil = Date.now() + 4 * 60 * 1000;
  else if (upd && st) dnsUpdatingUntil = 0;
  if (Date.now() < dnsUpdatingUntil) {
    return setDNSHome("wait", "Atualizando…", "Uma versão nova está sendo instalada. Leva menos de um minuto.");
  }
  const [state, title, text] = dnsHomeView(st, ygg, ca);
  setDNSHome(state, title, text);
}

// Cartão "Atualizações" dos detalhes técnicos. Devolve o estado, ou null com o serviço fora do ar.
async function refreshDNSUpdate() {
  const u = await fetch("/api/dns-update/status").then(r => (r.ok ? r.json() : null)).catch(() => null);
  const card = $("#dns-update-card");
  if (!u || !card) return u;
  card.style.display = u.supported ? "" : "none";
  const when = t => new Date(t).toLocaleString("pt-BR", { dateStyle: "short", timeStyle: "short" });
  const busy = { checking: "Procurando versão nova…", downloading: "Baixando a versão nova…", installing: "Instalando…" }[u.state];
  const lines = [busy || (u.error ? `Última tentativa: ${u.error}.` : u.last_check ? `Nenhuma versão nova (conferido em ${when(u.last_check)}).` : "Conferindo algumas vezes por dia.")];
  if (u.updated_at) lines.push(`Atualizado da versão ${u.previous} em ${when(u.updated_at)}.`);
  $("#dns-update-version").textContent = "v" + u.version;
  $("#dns-update-text").textContent = lines.join(" ");
  $("#dns-update-enabled").checked = u.enabled;
  $("#dns-update-check").disabled = !!busy;
  return u;
}

// ---- Meus domínios ----
const domPost = async (path, body) => {
  const r = await fetch("/api/dominios/" + path, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(body || {}),
  });
  const d = await r.json().catch(() => ({}));
  if (!r.ok) throw new Error(d.error || "Não deu certo. Tente de novo.");
  return d;
};

function domMsg(text, kind) {
  $("#dom-msg").textContent = text;
  $("#dom-msg").className = kind || "";
}

// Executa uma ação com o botão travado e mostra o resultado em uma frase.
async function domRun(btn, busy, fn) {
  btn.disabled = true;
  domMsg(busy);
  try {
    domMsg(await fn(), "ok");
  } catch (e) {
    domMsg(e.message.charAt(0).toUpperCase() + e.message.slice(1), "bad");
  }
  btn.disabled = false;
  refreshDomains();
}

async function refreshDomains() {
  const d = await fetch("/api/dominios").then(r => (r.ok ? r.json() : null)).catch(() => null);
  if (!d) return;
  // Enquanto o registro não abre, quem não tem domínio nem vê o botão.
  $("#dns-home-domains").style.display = d.ativo || d.dominios.length ? "" : "none";
  $("#dom-form").style.display = d.ativo ? "" : "none";
  if (d.chave) $("#dom-key").textContent = d.chave;
  const list = $("#dom-list");
  list.replaceChildren();
  if (!d.dominios.length) {
    list.append(Object.assign(document.createElement("p"), { textContent: "Você ainda não tem domínios." }));
  }
  for (const x of d.dominios) {
    const item = Object.assign(document.createElement("div"), { className: "dom-item" });
    const link = Object.assign(document.createElement("a"), { href: `https://${x.dominio}/`, target: "_blank", rel: "noopener", textContent: x.dominio });
    const here = (x.enderecos || []).includes(d.meu_endereco);
    const where = Object.assign(document.createElement("small"), { textContent: here ? "Aponta para este computador" : `Aponta para ${(x.enderecos || []).join(", ")}` });
    const button = (text, fn) => {
      const b = Object.assign(document.createElement("button"), { className: "btn small", textContent: text });
      b.style.marginRight = "8px";
      b.addEventListener("click", () => fn(b));
      return b;
    };
    item.append(link, where,
      button("Mudar endereço", b => domAsk(item, b, "Novo endereço (em branco = este computador)", "Salvar", v =>
        domRun(b, "Mudando…", async () => { await domPost("endereco", { dominio: x.dominio, endereco: v }); return `Pronto, ${x.dominio} mudou de endereço.`; }))),
      button("Transferir", b => domAsk(item, b, `Chave de quem vai receber ${x.dominio}. Não dá para desfazer.`, "Transferir para sempre", v =>
        domRun(b, "Transferindo…", async () => { await domPost("transferir", { dominio: x.dominio, chave: v }); return `Pronto, ${x.dominio} foi transferido.`; }))));
    list.append(item);
  }
}

// Pede um valor dentro do próprio cartão (sem caixas de diálogo do navegador).
function domAsk(item, opener, label, action, done) {
  item.querySelector("form")?.remove();
  const f = document.createElement("form");
  f.className = "dom-row";
  f.style.marginTop = "10px";
  const input = Object.assign(document.createElement("input"), { autocomplete: "off", spellcheck: false });
  input.setAttribute("aria-label", label);
  const text = Object.assign(document.createElement("p"), { textContent: label });
  text.style.flex = "1 0 100%";
  f.append(text, input, Object.assign(document.createElement("button"), { className: "btn green", textContent: action }));
  f.addEventListener("submit", e => { e.preventDefault(); done(input.value.trim()); });
  item.append(f);
  input.focus();
}

function openDomains() {
  document.body.classList.add("dom-open");
  $("#dom").style.display = "";
  refreshDomains();
}

// registro.bl manda para cá com #registrar=nome.bl: o nome vem preenchido, mas só vale se a
// pessoa clicar em Registrar.
function domFromLink() {
  if (location.hash === "#dominios") {
    history.replaceState(null, "", location.pathname);
    openDomains();
    return;
  }
  const m = location.hash.match(/^#registrar=([a-z0-9-]{1,63})(\.bl|\.lo)$/);
  if (!m) return;
  history.replaceState(null, "", location.pathname);
  $("#dom-name").value = m[1];
  $("#dom-tld").value = m[2];
  openDomains();
  domMsg(`Clique em Registrar para confirmar ${m[1]}${m[2]}.`);
  $("#dom-register").focus();
}

function initDomains() {
  $("#dns-home-domains").addEventListener("click", openDomains);
  $("#dom-back").addEventListener("click", () => {
    document.body.classList.remove("dom-open");
    $("#dom").style.display = "none";
    $("#dom-code").textContent = "";
    $("#dom-code").style.display = $("#dom-save").style.display = "none";
    $("#dom-show").style.display = "";
    domMsg("");
  });
  $("#dom-form").addEventListener("submit", e => {
    e.preventDefault();
    const name = $("#dom-name").value.trim().toLowerCase().replace(/\.(bl|lo)$/, "") + $("#dom-tld").value;
    domRun($("#dom-register"), "Registrando…", async () => {
      await domPost("registrar", { dominio: name, endereco: $("#dom-addr").value });
      $("#dom-name").value = $("#dom-addr").value = "";
      return `Pronto, ${name} é seu. Guarde o código de recuperação abaixo.`;
    });
  });
  $("#dom-show").addEventListener("click", async () => {
    try {
      $("#dom-code").textContent = (await domPost("codigo")).codigo;
      $("#dom-code").style.display = $("#dom-save").style.display = "";
      $("#dom-show").style.display = "none";
      refreshDomains();
    } catch (e) { domMsg(e.message, "bad"); }
  });
  $("#dom-save").addEventListener("click", () => {
    const text = `Código de recuperação dos meus domínios BuscaLogo\r\n\r\n${$("#dom-code").textContent}\r\n\r\nQuem tiver este código pode tomar os domínios. Não envie a ninguém.\r\n`;
    const a = Object.assign(document.createElement("a"), { href: URL.createObjectURL(new Blob([text], { type: "text/plain" })), download: "codigo-dominios-buscalogo.txt" });
    a.click();
    setTimeout(() => URL.revokeObjectURL(a.href), 1000);
  });
  $("#dom-recover-go").addEventListener("click", e => domRun(e.currentTarget, "Recuperando…", async () => {
    await domPost("recuperar", { codigo: $("#dom-recover").value });
    $("#dom-recover").value = "";
    return "Pronto, seus domínios estão neste computador.";
  }));
  window.addEventListener("hashchange", domFromLink);
  refreshDomains();
  setInterval(() => { if (document.visibilityState !== "hidden" && !document.querySelector("#dom-list form")) refreshDomains(); }, 10000);
  domFromLink();
}

function initDNSUpdate() {
  $("#tab-network").prepend($("#dns-update-card"));
  $("#dns-update-check").addEventListener("click", async () => {
    await fetch("/api/dns-update/check", { method: "POST" }).catch(() => null);
    refreshDNSUpdate();
  });
  $("#dns-update-enabled").addEventListener("change", async e => {
    const r = await fetch("/api/dns-update/enabled", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ enabled: e.target.checked }),
    }).catch(() => null);
    if (!r?.ok) toast("Não deu para salvar. Tente de novo.", 4000);
    refreshDNSUpdate();
  });
}

function setDNSHome(state, title, text) {
  $("#dns-home-dot").dataset.state = state;
  $("#dns-home-title").textContent = title;
  $("#dns-home-text").textContent = text;
}

// Um botão só: refaz o que estiver faltando (certificado, DNS) e religa a rede.
async function fixDNSHome() {
  const btn = $("#dns-home-fix");
  const label = btn.textContent;
  dnsHomeFixing = true;
  btn.disabled = true;
  btn.textContent = "Consertando…";
  setDNSHome("wait", "Consertando…", "Pode levar até um minuto. Não feche esta janela.");
  const json = async (url, opts) => {
    const r = await fetch(url, opts);
    if (!r.ok) throw new Error(`${url}: ${r.status}`);
    return r.json();
  };
  // Cada passo é independente: um que falhe não impede os outros.
  let failed = false;
  const step = async fn => {
    try { await fn(); } catch (e) { failed = true; console.warn("consertar:", e); }
  };
  await step(async () => {
    const ca = await json("/api/ca/status");
    if (!ca.system_trust_installed) await json("/api/ca/install-trust", { method: "POST" });
  });
  await step(async () => {
    const st = await json("/api/status");
    if (st.dns_mode !== "system") await json("/api/dns/enable-system", { method: "POST" });
  });
  await step(() => json("/api/system/restart-network", { method: "POST" }));
  await new Promise(r => setTimeout(r, 3000));
  dnsHomeFixing = false;
  btn.disabled = false;
  btn.textContent = label;
  await refreshDNSHome();
  if (failed && $("#dns-home-dot").dataset.state !== "ok") {
    toast("Não deu para consertar tudo. Reinicie o computador e tente de novo.", 8000);
  }
}

function initDNSHome() {
  $("#dns-home").style.display = "";
  initDNSUpdate();
  initDomains();
  $("#dns-home-fix").addEventListener("click", fixDNSHome);
  $("#dns-home-details").addEventListener("click", e => {
    const open = document.body.classList.toggle("dns-details");
    e.currentTarget.setAttribute("aria-expanded", String(open));
    e.currentTarget.textContent = open ? "Esconder detalhes" : "Detalhes técnicos";
  });
  // No app de Linux o painel vive em um iframe: quem abre o navegador é a janela de fora.
  $("#dns-home-open").addEventListener("click", e => {
    if (window.parent === window) return;
    e.preventDefault();
    window.parent.postMessage({ type: "buscalogo-open-home" }, "*");
  });
  refreshDNSHome();
  setInterval(() => {
    if (document.visibilityState !== "hidden") refreshDNSHome();
  }, 4000);
}

function applyDNSProfile() {
  if (dnsProfileApplied) return;
  dnsProfileApplied = true;
  document.body.classList.add("profile-dns");
  initDNSHome();
  // Quem só usa a rede precisa de duas coisas: a malha (Rede) e o resolver (DNS).
  document.querySelectorAll(".tab").forEach(tab => {
    if (!["network", "dns"].includes(tab.dataset.tab)) tab.style.display = "none";
  });
  // Identidade (exportar/importar) e abrir o DNS para a malha são coisas de quem opera um nó.
  const idCard = $("#ygg-export")?.closest(".card");
  if (idCard) idCard.style.display = "none";
  const dnsExternal = $("#dns-external");
  if (dnsExternal) dnsExternal.style.display = "none";
  document.querySelector('.tab[data-tab="network"]')?.click();
  document.title = "BuscaLogo DNS";
  // Troca só o texto do nome do produto, preservando os elementos (versão, links).
  document.querySelectorAll("header, footer").forEach(root => {
    const walker = document.createTreeWalker(root, NodeFilter.SHOW_TEXT);
    while (walker.nextNode()) {
      walker.currentNode.data = walker.currentNode.data.replace("BuscaLogo Agent", "BuscaLogo DNS");
    }
  });
  // O cartão da CA mora na aba Sites (escondida aqui): leva para a aba DNS, sem "renovar".
  const caCard = $("#ca-badge")?.closest(".card");
  const dnsTab = $("#tab-dns");
  if (caCard && dnsTab) {
    dnsTab.appendChild(caCard);
    const title = caCard.querySelector("h2");
    if (title) title.textContent = "Certificado da rede (CA BuscaLogo)";
    const renew = $("#ca-renew");
    if (renew) renew.style.display = "none";
    const hints = caCard.querySelectorAll("p.hint");
    if (hints[0]) hints[0].textContent = "Os sites .bl / .lo usam HTTPS assinado pela CA BuscaLogo. Com a raiz instalada, eles abrem sem aviso de certificado.";
    if (hints[1] && hints[1].id !== "ca-status-hint") hints[1].style.display = "none";
    const install = $("#ca-install-trust");
    if (install) install.textContent = "Instalar certificado (sistema + navegadores)";
  }
  refreshCAStatus();
}

// A resposta diz mesmo se há conta? Só vale como "não há" quando o Agent afirma isso; uma falha
// nunca pode virar convite para criar outra conta.
function accountIsKnown(d) {
  if (!d || typeof d !== "object" || d.conta_indisponivel === true) return false;
  if (d.profile === "dns" || d.account_disabled === true || d.logged_in === true || d.has_account === true) return true;
  return d.has_account === false && typeof d.setup_required === "boolean";
}

const ACCOUNT_STARTING = 60000; // até aqui, a demora é o normal de uma partida
let accountRetry = 0;
let accountSeq = 0, accountApplied = 0; // ordem dos pedidos: uma resposta atrasada não vale mais
let accountLast = null; // última resposta aplicada; null enquanto não se sabe da conta
let accountAnswered = false; // já houve uma resposta que diz se há conta
let accountSeen = false; // esta página já viu a conta deste computador
let waitSince = 0, unavailableSince = 0;

function showAccountWait(d) {
  if (dnsProfileApplied) return; // o cliente só-DNS não tem conta
  const now = Date.now();
  waitSince ||= now;
  const why = d?.conta_indisponivel === true && d.error ? String(d.error) : "";
  if (why) unavailableSince ||= now;
  let text = "O BuscaLogo não está respondendo";
  if (!accountSeen && now - waitSince < ACCOUNT_STARTING) text = "O BuscaLogo ainda está iniciando";
  else if (why) text = why[0].toUpperCase() + why.slice(1);
  else if (accountSeen) text = "Não foi possível consultar a conta";
  const msg = $("#setup-wait-msg");
  if (msg) msg.textContent = `${text}. Tentando de novo…`;
  const calm = $("#setup-wait-calm");
  if (calm) calm.style.display = accountSeen ? "block" : "none";
  // O banco pode não abrir nunca: restaurar o backup e reparar funcionam sem ele. Criar conta, não.
  const exit = $("#setup-wait-exit");
  if (exit) exit.style.display = unavailableSince && now - unavailableSince >= ACCOUNT_STARTING ? "block" : "none";
  setSetupGate(true, "wait");
}

function waitForAccount(d) {
  clearTimeout(accountRetry);
  accountRetry = setTimeout(refreshAccountInfo, 2000);
  showAccountWait(d);
}

// seq é a ordem do pedido que trouxe a resposta; entrar, criar e restaurar contam como a mais nova.
function applyAccountMe(d, seq = ++accountSeq) {
  if (seq < accountApplied) return;
  accountApplied = seq;
  if (!accountIsKnown(d)) {
    accountLast = null;
    waitForAccount(d);
    return;
  }
  accountLast = d;
  accountAnswered = true;
  accountSeen = d.logged_in === true || d.has_account === true;
  waitSince = unavailableSince = 0;
  clearTimeout(accountRetry);
  if (d.profile === "dns" || d.account_disabled === true) {
    applyDNSProfile();
    setSetupGate(false, "");
    return;
  }
  const hasAccount = d.has_account === true;
  const loggedIn = d.logged_in === true;
  // Pela rede, antes de entrar, a situação da chave não vem: fica a última conhecida.
  if (loggedIn) setKeyState("ok");
  else if (d.chave) setKeyState(d.chave);
  else if (!hasAccount) setKeyState(d.setup_required ? "" : "sem_cadastro");
  if (!hasAccount) {
    setSetupGate(true, "register");
  } else if (!loggedIn) {
    setSetupGate(true, "login");
  } else {
    setSetupGate(false, "");
  }

  const out = $("#account-logged-out");
  const inn = $("#account-logged-in");
  if (!out || !inn) return;
  if (loggedIn && d.user) {
    out.style.display = "none";
    inn.style.display = "block";
    const u = d.user;
    if ($("#account-display-name")) $("#account-display-name").textContent = u.displayName || u.username || "—";
    if ($("#account-server-id")) $("#account-server-id").textContent = d.server_id || "—";
    if ($("#account-pubkey")) $("#account-pubkey").textContent = u.publicKey || "—";
    if ($("#account-signing-status")) {
      $("#account-signing-status").textContent = d.signing
        ? "assinados com esta conta"
        : "login ok, sem chave";
    }
  } else {
    out.style.display = "block";
    inn.style.display = "none";
  }
}

// Devolve a resposta do Agent, ou null quando não deu para saber da conta (e aí tenta de novo sozinho).
async function refreshAccountInfo() {
  const seq = ++accountSeq;
  // Na abertura, um pedido que não volta deixaria a página em branco.
  const slow = accountAnswered ? 0 : setTimeout(() => { if (!accountAnswered && !waitSince) showAccountWait(null); }, 3000);
  let d = null;
  try {
    const r = await fetch("/api/account/me", { credentials: "same-origin" });
    if (r.ok) d = await r.json();
  } catch {} // Agent parado ou reiniciando, ou resposta que não é JSON
  clearTimeout(slow);
  applyAccountMe(d, seq);
  return accountLast;
}

async function bootAccountGate() {
  let d = await refreshAccountInfo();
  // Restart: CouchDB/sessão podem demorar. Sem resposta, espera o quanto for preciso; com conta e
  // sem sessão, pergunta por mais alguns segundos.
  for (let i = 0; i < 12; ) {
    if (d && (d.logged_in === true || d.has_account === false)) return d;
    if (d) i++;
    await new Promise(r => setTimeout(r, 1000));
    d = await refreshAccountInfo();
  }
  return d;
}

// Já existe uma conta neste computador: explica o que se perde e só substitui com a confirmação.
const REPLACE_WARNING = `Este computador já tem uma conta.

Se você criar outra no lugar dela:
• os domínios .bl e .lo registrados com a conta atual não poderão mais ser alterados nem transferidos neste computador;
• os sites que você publica com esses domínios podem parar de funcionar.

Antes de continuar, entre na conta atual e use “Baixar backup + chave”.
Uma cópia da chave atual fica guardada na pasta de dados do BuscaLogo, mas não conte só com ela.

Substituir a conta atual mesmo assim?`;

// Sem a chave não há conta atual para abrir: o conselho de baixar o backup não serve.
const LOST_KEY_WARNING = `A chave da conta deste computador sumiu ou está danificada.

Se você criar outra conta:
• os domínios .bl e .lo da conta anterior só voltam com o backup dela; a conta nova não consegue alterá-los nem transferi-los;
• os sites que você publica com esses domínios podem parar de funcionar.

Se você ainda pode encontrar o arquivo do backup, cancele e procure-o antes.

Criar outra conta mesmo assim?`;

// Há o arquivo de uma chave, mas nenhum cadastro: não há conta em que entrar.
const ORPHAN_KEY_WARNING = `Este computador tem a chave de uma conta, mas não o cadastro dela.

Se você criar outra conta:
• os domínios .bl e .lo registrados com essa chave só voltam com o backup daquela conta; a conta nova não consegue alterá-los nem transferi-los;
• uma cópia da chave atual fica guardada na pasta de dados do BuscaLogo, mas não conte só com ela.

Se você tem o arquivo do backup, cancele e restaure-o.

Criar outra conta mesmo assim?`;

// Situação da chave deste computador, como /api/account/me informa: "ok", "ausente", "danificada",
// "outra" (de uma conta sem cadastro aqui), "sem_cadastro" ou "" (não se sabe, ou não há conta).
let keyState = "";
const keyIsLost = () => ["ausente", "danificada", "outra"].includes(keyState);

// Mostra ou esconde a saída de quem não tem backup. Só mexe no formulário quando a situação muda,
// para não reabrir o que a pessoa fechou nem apagar o que ela está escrevendo.
function setKeyState(state) {
  const wasLost = keyIsLost();
  if (state === "sem_cadastro" && keyState !== state) openBackupForm("#setup-import-file");
  keyState = state;
  const lost = keyIsLost();
  const box = $("#gate-lost-key");
  if (box) box.style.display = lost ? "block" : "none";
  const orphan = $("#setup-orphan-key");
  if (orphan) orphan.style.display = state === "sem_cadastro" ? "block" : "none";
  // Com a chave de uma conta aqui, não é o primeiro uso: a tela oferece o backup.
  const title = $("#setup-title");
  if (title) title.textContent = state === "sem_cadastro" ? "Restaure sua conta" : "Crie sua conta";
  const intro = $("#setup-intro");
  if (intro) intro.style.display = state === "sem_cadastro" ? "none" : "";
  if (lost && !wasLost) openBackupForm("#gate-import-file");
  if (!lost && wasLost) {
    for (const id of ["#gate-new-password", "#gate-new-password-confirm"]) if ($(id)) $(id).value = "";
    const form = $("#gate-new-username")?.closest("details");
    if (form) form.open = false;
  }
}

function replaceWarning() {
  if (keyIsLost()) return LOST_KEY_WARNING;
  return keyState === "sem_cadastro" ? ORPHAN_KEY_WARNING : REPLACE_WARNING;
}

async function registerAccount(username, password) {
  const send = async (extra) => {
    const r = await fetch("/api/account/register", {
      method: "POST",
      credentials: "same-origin",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ username, password, ...extra }),
    });
    return { r, d: await r.json() };
  };
  let { r, d } = await send({});
  if (r.status === 409 && d.conta_existente) {
    const lost = keyIsLost();
    if (!window.confirm(replaceWarning())) throw new Error("Nada foi mudado: nenhuma conta foi criada. Entre com a conta deste computador ou restaure o backup dela.");
    ({ r, d } = await send(lost ? { substituir_conta: true, chave_perdida: true } : { substituir_conta: true }));
    if (d.chave) setKeyState(d.chave); // a chave voltou a servir: esta saída não é mais para agora
  }
  if (!r.ok || d.ok === false) throw new Error(d.error || "falha no cadastro");
  return d;
}

async function accountRegister() {
  const username = $("#account-username")?.value?.trim();
  const password = $("#account-password")?.value || "";
  showAccountMsg("");
  try {
    const d = await registerAccount(username, password);
    applyAccountMe(d.me || { logged_in: true, user: d.user, signing: true, has_account: true, setup_required: false });
    toast("Conta criada — baixe o backup com a chave!");
    showAccountMsg(d.message || "Conta criada. Use “Baixar backup + chave”.", false);
  } catch (e) {
    showAccountMsg(String(e.message || e), true);
    toast("Erro: " + (e.message || e), 4000);
  }
}

async function setupRegister() {
  const username = $("#setup-username")?.value?.trim();
  const password = $("#setup-password")?.value || "";
  const confirm = $("#setup-password-confirm")?.value || "";
  showSetupMsg("");
  if (password !== confirm) {
    showSetupMsg("As senhas não coincidem", true);
    return;
  }
  try {
    const d = await registerAccount(username, password);
    applyAccountMe(d.me || { logged_in: true, user: d.user, signing: true, has_account: true, setup_required: false });
    toast("Conta criada — sistema liberado");
    // incentiva backup na aba Perfil
    document.querySelector('.tab[data-tab="profile"]')?.click();
    showAccountMsg("Baixe o backup com a chave privada e guarde em local seguro.", false);
  } catch (e) {
    showSetupMsg(String(e.message || e), true);
  }
}

// A chave da conta sumiu do computador: já deixa à mão o formulário de restaurar o backup.
function openBackupForm(input) {
  const box = $(input)?.closest("details");
  if (box) box.open = true;
}

async function accountLogin() {
  const username = $("#account-username")?.value?.trim();
  const password = $("#account-password")?.value || "";
  showAccountMsg("");
  try {
    const r = await fetch("/api/account/login", {
      method: "POST",
      credentials: "same-origin",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ username, password }),
    });
    const d = await r.json();
    if (d.chave_ausente) openBackupForm("#account-import-file");
    if (!r.ok) throw new Error(d.error || "falha no login");
    applyAccountMe(d.me || { logged_in: true, user: d.user, signing: true, has_account: true, setup_required: false });
    toast("Login ok — scrapes serão assinados");
    showAccountMsg("");
  } catch (e) {
    showAccountMsg(String(e.message || e), true);
    toast("Erro: " + (e.message || e), 4000);
  }
}

async function accountLogout() {
  try {
    await fetch("/api/account/logout", { method: "POST", credentials: "same-origin" });
  } catch {}
  await refreshAccountInfo();
  toast("Sessão encerrada — faça login para continuar");
}

async function gateNewAccount() {
  const username = $("#gate-new-username")?.value?.trim();
  const password = $("#gate-new-password")?.value || "";
  showGateLoginMsg("");
  if (password !== ($("#gate-new-password-confirm")?.value || "")) {
    showGateLoginMsg("As senhas não coincidem", true);
    return;
  }
  try {
    const d = await registerAccount(username, password);
    applyAccountMe(d.me || { logged_in: true, user: d.user, signing: true, has_account: true });
    toast("Conta criada — baixe o backup com a chave!", 5000);
  } catch (e) {
    showGateLoginMsg(String(e.message || e), true);
  }
}

async function gateLogin() {
  const username = $("#gate-login-username")?.value?.trim();
  const password = $("#gate-login-password")?.value || "";
  showGateLoginMsg("");
  try {
    const r = await fetch("/api/account/login", {
      method: "POST",
      credentials: "same-origin",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ username, password }),
    });
    const d = await r.json();
    if (d.chave_ausente) setKeyState(d.chave_danificada ? "danificada" : "ausente");
    if (!r.ok) throw new Error(d.error || "falha no login");
    applyAccountMe(d.me || { logged_in: true, user: d.user, signing: true, has_account: true });
    toast("Login ok — sistema liberado");
  } catch (e) {
    showGateLoginMsg(String(e.message || e), true);
  }
}

// Restaura o backup escolhido nos campos `${form}-file` e `${form}-password`.
async function importBackupFrom(form, showMsg) {
  const file = $(`${form}-file`)?.files?.[0];
  const password = $(`${form}-password`)?.value || "";
  if (!file) { showMsg("Selecione o arquivo de backup", true); return; }
  showMsg("");
  try {
    const text = await file.text();
    const backup = JSON.parse(text);
    const r = await fetch("/api/account/import", {
      method: "POST",
      credentials: "same-origin",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ backup, password }),
    });
    const d = await r.json();
    if (!r.ok) throw new Error(d.error || "falha na importação");
    applyAccountMe(d.me || { logged_in: true, user: d.user, signing: true, has_account: true, setup_required: false });
    toast("Conta recuperada — sistema liberado");
  } catch (e) {
    showMsg(String(e.message || e), true);
  }
}

const gateImport = () => importBackupFrom("#gate-import", showGateLoginMsg);
const setupImport = () => importBackupFrom("#setup-import", showSetupMsg);
const waitImport = () => importBackupFrom("#wait-import", showWaitMsg);

function showWaitMsg(msg, isErr) {
  const el = $("#setup-wait-result");
  if (!el) return;
  el.style.display = msg ? "block" : "none";
  el.textContent = msg || "";
  el.style.color = isErr ? "var(--red)" : "";
}

async function repairDatabase() {
  const btn = $("#wait-repair");
  btn.disabled = true;
  showWaitMsg("Reparando o banco de dados. Pode levar até dois minutos…");
  try {
    const r = await fetch("/api/couchdb/repair", { method: "POST", credentials: "same-origin" });
    const d = await r.json();
    if (r.status === 409) { // o reparo automático chegou antes
      showWaitMsg("O banco de dados já está sendo reparado. Aguarde um pouco.");
    } else if (!r.ok) {
      throw new Error(d.error || "falha no reparo");
    } else {
      showWaitMsg("Banco de dados reparado.");
    }
  } catch (e) {
    showWaitMsg(`O reparo não funcionou: ${e.message || e}`, true);
  }
  btn.disabled = false;
  refreshAccountInfo();
}

function saveTextViaShell(filename, content) {
  return new Promise((resolve, reject) => {
    if (!window.parent || window.parent === window) {
      resolve(null); // não está no shell Neutralino
      return;
    }
    const requestId = `save-${Date.now()}-${Math.random().toString(16).slice(2)}`;
    const onMsg = (ev) => {
      const data = ev.data;
      if (!data || data.type !== "buscalogo:save-file-result" || data.requestId !== requestId) return;
      window.removeEventListener("message", onMsg);
      clearTimeout(timer);
      if (data.cancelled) resolve({ cancelled: true });
      else if (data.ok) resolve({ path: data.path });
      else reject(new Error(data.error || "falha ao salvar"));
    };
    const timer = setTimeout(() => {
      window.removeEventListener("message", onMsg);
      reject(new Error("tempo esgotado ao escolher o arquivo"));
    }, 180000);
    window.addEventListener("message", onMsg);
    window.parent.postMessage({
      type: "buscalogo:save-file",
      requestId,
      filename,
      content,
    }, "*");
  });
}

function downloadBlobFallback(filename, text) {
  const blob = new Blob([text], { type: "application/json" });
  const a = document.createElement("a");
  a.href = URL.createObjectURL(blob);
  a.download = filename;
  a.click();
  URL.revokeObjectURL(a.href);
}

async function accountExport() {
  try {
    const r = await fetch("/api/account/export", { credentials: "same-origin" });
    if (!r.ok) {
      const d = await r.json().catch(() => ({}));
      throw new Error(d.error || "falha ao exportar");
    }
    const text = await r.text();
    const dispo = r.headers.get("Content-Disposition") || "";
    const m = /filename="?([^"]+)"?/.exec(dispo);
    const name = m ? m[1] : `buscalogo-backup-${Date.now()}.json`;

    const viaShell = await saveTextViaShell(name, text);
    if (viaShell === null) {
      downloadBlobFallback(name, text);
      toast("Backup baixado — guarde em local seguro");
      return;
    }
    if (viaShell.cancelled) {
      toast("Salvamento cancelado");
      return;
    }
    toast(`Backup salvo em ${viaShell.path}`, 5000);
  } catch (e) {
    toast("Erro: " + (e.message || e), 4000);
  }
}

async function accountImport() {
  const file = $("#account-import-file")?.files?.[0];
  const password = $("#account-import-password")?.value || "";
  if (!file) { toast("Selecione o arquivo de backup"); return; }
  showAccountMsg("");
  try {
    const text = await file.text();
    const backup = JSON.parse(text);
    const r = await fetch("/api/account/import", {
      method: "POST",
      credentials: "same-origin",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ backup, password }),
    });
    const d = await r.json();
    if (!r.ok) throw new Error(d.error || "falha na importação");
    applyAccountMe(d.me || { logged_in: true, user: d.user, signing: true, has_account: true, setup_required: false });
    toast("Conta recuperada");
    showAccountMsg(d.message || "Conta recuperada", false);
  } catch (e) {
    showAccountMsg(String(e.message || e), true);
    toast("Erro: " + (e.message || e), 4000);
  }
}

async function refreshExtensionInfo() {
  try {
    const r = await fetch("/api/extension/info");
    const d = await r.json();
    const rootEl = $("#ext-root-path");
    const chromeEl = $("#ext-chrome-ready");
    const firefoxEl = $("#ext-firefox-ready");
    const openStore = $("#ext-open-store");
    // Web Store usa o navegador padrão se Chrome não estiver no PATH (ex.: Windows).
    if (openStore) openStore.disabled = false;
    if (rootEl) rootEl.textContent = d.root || "\u2014";
    if (chromeEl) {
      const parts = [];
      parts.push(d.chrome?.ready ? "pronta" : "não encontrada");
      if (d.chrome?.browser_ok) parts.push("navegador ok");
      else parts.push("navegador não encontrado");
      chromeEl.textContent = parts.join(" · ");
    }
    if (firefoxEl) {
      const parts = [];
      parts.push(d.firefox?.ready ? "pronta" : "não encontrada");
      if (d.firefox?.browser_ok) parts.push("navegador ok");
      else parts.push("navegador não encontrado");
      firefoxEl.textContent = parts.join(" · ");
    }
    const launchChrome = $("#ext-launch-chrome");
    const shortcut = $("#ext-shortcut-chrome");
    const launchFirefox = $("#ext-launch-firefox");
    const openDir = $("#ext-open-chrome-dir");
    if (launchChrome) launchChrome.disabled = !(d.chrome?.ready && d.chrome?.browser_ok);
    if (shortcut) shortcut.disabled = !(d.chrome?.ready && d.chrome?.browser_ok);
    if (launchFirefox) launchFirefox.disabled = !(d.firefox?.ready && d.firefox?.browser_ok);
    if (openDir) openDir.disabled = !d.chrome?.ready && !d.firefox?.ready;
  } catch {
    const rootEl = $("#ext-root-path");
    if (rootEl) rootEl.textContent = "erro ao consultar";
  }
}

async function openChromeWebStore() {
  showExtMsg("");
  try {
    const r = await fetch("/api/extension/open-store", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ browser: "chrome" }),
    });
    const d = await r.json();
    if (!r.ok || !d.ok) throw new Error(d.error || d.message || "falha ao abrir a loja");
    showExtMsg(d.message || "Chrome Web Store aberta.");
    toast("Chrome Web Store aberta");
  } catch (e) {
    showExtMsg(String(e.message || e));
    toast("Erro: " + (e.message || e), 4000);
  }
}

function showExtMsg(text) {
  const el = $("#ext-launch-msg");
  if (!el) return;
  el.style.display = text ? "block" : "none";
  el.textContent = text || "";
}

async function launchExtension(browser) {
  showExtMsg("");
  try {
    const r = await fetch("/api/extension/launch", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ browser }),
    });
    const d = await r.json();
    if (!r.ok || !d.ok) throw new Error(d.error || "falha");
    showExtMsg(d.message || "Pronto.");
    toast(browser === "chrome" ? "Chrome aberto com a extensão" : "Firefox preparado");
  } catch (e) {
    toast("Erro: " + (e.message || e), 4000);
    showExtMsg(String(e.message || e));
  }
}

async function createChromeShortcut() {
  try {
    const r = await fetch("/api/extension/shortcut", { method: "POST" });
    const d = await r.json();
    if (!r.ok || !d.ok) throw new Error(d.error || "falha");
    toast(d.message || "Atalho criado");
    showExtMsg(d.message + (d.desktop ? " (" + d.desktop + ")" : ""));
  } catch (e) {
    toast("Erro: " + (e.message || e), 4000);
  }
}

async function openExtensionDir(browser) {
  try {
    const r = await fetch("/api/extension/open-dir", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ browser: browser || "chrome", open_ui: false }),
    });
    const d = await r.json();
    if (!r.ok || !d.ok) throw new Error(d.error || "falha");
    toast("Pasta aberta");
  } catch (e) {
    toast("Erro: " + (e.message || e), 4000);
  }
}

let sqliteInfoBusy = false;

async function refreshSqliteInfo() {
  if (sqliteInfoBusy) return;
  sqliteInfoBusy = true;
  try {
    const ctrl = new AbortController();
    const t = setTimeout(() => ctrl.abort(), 6000);
    const [infoR, statusR] = await Promise.all([
      fetch("/api/scraper/info", { signal: ctrl.signal }),
      fetch("/api/status", { signal: ctrl.signal }),
    ]);
    clearTimeout(t);
    const info = (await infoR.json()).info || {};
    const st = info.storage || {};
    const status = await statusR.json();
    const scrap = status.services?.scraper || {};
    const pathEl = $("#sqlite-path");
    const docsEl = $("#sqlite-docs");
    const hostsEl = $("#sqlite-hosts");
    const sizeEl = $("#sqlite-size");
    const backendEl = $("#sqlite-backend");
    const stateEl = $("#sqlite-scraper-state");
    const badge = $("#sqlite-badge");
    if (backendEl) backendEl.textContent = info.backend || st.backend || "sqlite";
    if (pathEl) pathEl.textContent = st.path || "\u2014";
    if (docsEl) docsEl.textContent = st.doc_count != null ? String(st.doc_count) : "\u2014";
    if (hostsEl) hostsEl.textContent = st.host_databases != null ? String(st.host_databases) : "\u2014";
    if (sizeEl) sizeEl.textContent = st.file_size != null ? fmtBytes(st.file_size) : "\u2014";
    if (stateEl) stateEl.textContent = stateLabel(scrap.state || (info.running ? "running" : "stopped"));
    if (badge) {
      badge.textContent = (info.backend || st.backend) === "sqlite" ? "sqlite" : (info.backend || "local");
      badge.className = "badge ok";
    }
  } catch {
    const pathEl = $("#sqlite-path");
    if (pathEl) pathEl.textContent = "erro ao consultar";
  } finally {
    sqliteInfoBusy = false;
  }
}

async function refreshCouchInfo() {
  if (couchInfoBusy) return;
  couchInfoBusy = true;
  try {
    const ctrl = new AbortController();
    const t = setTimeout(() => ctrl.abort(), 6000);
    const r = await fetch("/api/couchdb/info", { signal: ctrl.signal });
    clearTimeout(t);
    const d = await r.json();
    const info = d.info || {};
    const urlEl = $("#couch-url");
    const countEl = $("#couch-dbs-count");
    const userEl = $("#couch-admin-user");
    const passEl = $("#couch-admin-pass");
    if (urlEl) urlEl.textContent = info.url || "\u2014";
    if (userEl) userEl.textContent = info.admin_user || "\u2014";
    if (passEl && !passEl.dataset.secret) {
      passEl.textContent = "guardada neste computador";
      passEl.title = info.credential_file ? `Arquivo: ${info.credential_file}` : "";
    }
    if (countEl) {
      const dbs = info.databases || [];
      countEl.textContent = info.reachable ? `${dbs.length} (${info.version || "?"})` : "offline";
    }
    const scrapeEl = $("#couch-scraping-size");
    if (scrapeEl) {
      const sc = info.scraping || {};
      if (!info.reachable) scrapeEl.textContent = "offline";
      else if (sc.legacy_bytes != null || sc.file_size != null) {
        const hostN = sc.host_databases ?? 0;
        const parts = [];
        if (sc.legacy_bytes > 0) parts.push(`legado ${fmtBytes(sc.legacy_bytes)}`);
        if (hostN > 0) parts.push(`${hostN} site(s)`);
        if (!parts.length) parts.push(`${fmtBytes(sc.file_size || 0)} · ${sc.doc_count ?? 0} docs`);
        scrapeEl.textContent = parts.join(" · ");
      } else scrapeEl.textContent = "\u2014";
    }
  } catch {
    const countEl = $("#couch-dbs-count");
    if (countEl) countEl.textContent = "erro";
  } finally {
    couchInfoBusy = false;
  }
}

async function refreshYggdrasilInfo() {
  try {
    const r = await fetch("/api/yggdrasil/info");
    const d = await r.json();
    const info = d.info || {};
    if (info.reachable && info.self) {
      yggAddr = info.self.address || "";
      $("#ygg-addr").textContent = yggAddr;
      $("#ygg-addr").title = info.self.key || "";
      $("#ygg-addr-display").textContent = yggAddr;
      $("#ygg-pubkey").textContent = info.self.key || "";
      $("#ygg-dot-network").dataset.state = "running";
      renderPeers(info.peers || []);
    } else {
      const placeholder = info.socket_exists ? "socket OK, aguardando..." : "n\u00e3o conectado";
      $("#ygg-addr").textContent = placeholder;
      $("#ygg-addr").title = info.error || "";
      $("#ygg-addr-display").textContent = placeholder;
      $("#ygg-pubkey").textContent = "\u2014";
      $("#ygg-dot-network").dataset.state = "stopped";
      renderPeers([]);
    }
    $("#ygg-peers-count").textContent = Array.isArray(info.peers) ? info.peers.length : "\u2014";
  } catch (e) {
    $("#ygg-addr").textContent = "\u2014";
    $("#ygg-addr-display").textContent = "\u2014";
    $("#ygg-peers-count").textContent = "\u2014";
    $("#ygg-pubkey").textContent = "\u2014";
    $("#ygg-dot-network").dataset.state = "stopped";
    renderPeers([]);
  }
}

function renderPeers(peers) {
  const container = $("#ygg-peers-list");
  const badge = $("#ygg-peers-badge");
  if (!container) return;
  const count = Array.isArray(peers) ? peers.length : 0;
  if (badge) badge.textContent = count;
  container.innerHTML = "";
  if (count === 0) {
    container.innerHTML = '<div class="muted" style="padding:8px 0">Nenhum peer conectado.</div>';
    return;
  }
  peers.forEach(p => {
    const row = document.createElement("div");
    row.className = "peer-row";
    const uptime = p.uptime ? fmtUptime(p.uptime) : "";
    const ep = p.endpoint || "";
    const key = p.key ? p.key.substring(0, 16) + "..." : "";
    row.innerHTML = `
      <span class="peer-endpoint" title="${escapeAttr(ep)}">${escapeHtml(ep)}</span>
      <span class="peer-key" title="${escapeAttr(p.key || "")}">${escapeHtml(key)}</span>
      <span class="peer-uptime">${uptime}</span>
    `;
    container.appendChild(row);
  });
}

async function openExternal(url) {
  try {
    const r = await fetch("/api/open-url", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ url }),
    });
    if (!r.ok) {
      const e = await r.json().catch(() => ({}));
      toast("Erro ao abrir: " + (e.error || "falha"), 3000);
      return false;
    }
    return true;
  } catch {
    window.open(url, "_blank", "noopener,noreferrer");
    return true;
  }
}

async function renderSites() {
  try {
    const r = await fetch("/api/sites");
    const d = await r.json();
    const sites = d.sites || [];
    $("#sites-list").innerHTML = "";
    if (sites.length === 0) {
      $("#sites-list").innerHTML = '<div class="muted" style="padding:8px 0">Nenhum site configurado.</div>';
      return;
    }
    sites.forEach(s => {
      const row = document.createElement("div");
      row.className = "site-row" + (s.enabled ? " site-row-open" : "");
      const detail = s.type === "proxy" ? (s.upstream || "proxy") : (s.root || "static");
      const linkUrl = siteUrl(s.host, currentWebPort, currentDNSMode);
      row.innerHTML = `
        <button type="button" class="site-host${s.enabled ? "" : " disabled"}" data-site-open="${escapeAttr(linkUrl)}" title="${escapeAttr(linkUrl)}" ${s.enabled ? "" : "disabled"}>${escapeHtml(s.host)}</button>
        <span class="site-type">${escapeHtml(s.type || "static")}</span>
        <span class="site-detail">${escapeHtml(detail)}</span>
        <span class="site-status">${s.enabled ? "ativo" : "inativo"}</span>
        <button type="button" class="btn small site-open-btn" data-site-open="${escapeAttr(linkUrl)}" ${s.enabled ? "" : "disabled"}>abrir</button>
        <button type="button" class="btn small red" data-site-del="${escapeAttr(s.host)}">remover</button>
      `;
      $("#sites-list").appendChild(row);
    });
    $("#sites-list").querySelectorAll("[data-site-open]").forEach(btn => {
      btn.addEventListener("click", async (e) => {
        e.stopPropagation();
        if (btn.disabled) return;
        await openExternal(btn.dataset.siteOpen);
      });
    });
    $("#sites-list").querySelectorAll("button[data-site-del]").forEach(btn => {
      btn.addEventListener("click", () => deleteSite(btn.dataset.siteDel));
    });
  } catch (e) {
    $("#sites-list").innerHTML = '<div class="muted" style="padding:8px 0;color:var(--red)">Erro ao carregar sites.</div>';
  }
}

function escapeAttr(s) { return (s || "").replace(/"/g, "&quot;"); }
function escapeHtml(s) {
  return (s || "").replace(/[&<>"']/g, c => ({ "&":"&amp;","<":"&lt;",">":"&gt;",'"':"&quot;","'":"&#39;" }[c]));
}

function upstreamItem(s) {
  return `<div style="display:flex;align-items:center;gap:6px;padding:2px 0">
    <span style="flex:1">\u2022 ${escapeHtml(s)}</span>
    <button class="btn mini red" onclick="removeUpstream('${escapeHtml(s)}')" title="Remover">\u2715</button>
  </div>`;
}

async function addUpstream() {
  const input = $("#dns-upstream-input");
  const server = input.value.trim();
  if (!server) return;
  input.disabled = true;
  try {
    const r = await fetch("/api/dns/upstream", {
      method: "POST",
      headers: {"Content-Type": "application/json"},
      body: JSON.stringify({server}),
    });
    if (r.ok) {
      input.value = "";
      fetchDNSStatus();
    } else {
      const e = await r.json();
      toast("Erro: " + (e.error || "falha"), 3000);
    }
  } catch {
    toast("Erro de conexao", 3000);
  }
  input.disabled = false;
  input.focus();
}

async function removeUpstream(server) {
  const r = await fetch("/api/dns/upstream/" + encodeURIComponent(server), {method: "DELETE"});
  if (r.ok) {
    fetchDNSStatus();
  } else {
    const e = await r.json();
    toast("Erro: " + (e.error || "falha"), 3000);
  }
}

async function toggleDNSExternal() {
  const btn = $("#dns-external");
  const wasExternal = btn.textContent.includes("Fechar");
  const newVal = !wasExternal;
  btn.disabled = true;
  btn.textContent = "aplicando...";
  try {
    const r = await fetch("/api/config", {
      method: "PUT",
      headers: {"Content-Type": "application/json"},
      body: JSON.stringify({dns: {external_listen: newVal}}),
    });
    if (!r.ok) {
      const e = await r.json();
      toast("Erro: " + (e.error || "falha"), 3000);
      return;
    }
    // Restart CoreDNS via service restart
    await fetch("/api/service/coredns/restart", {method: "POST"});
    toast("DNS " + (newVal ? "aberto" : "fechado") + " para rede externa", 2000);
  } catch {
    toast("Erro de conexao", 3000);
  }
  btn.disabled = false;
  fetchDNSStatus();
}

function siteUrl(host, port, dnsMode) {
  const h = host.replace(/:\d+$/, "");
  const useHost = dnsMode === "system" ? h : "127.0.0.1";
  // Prefere HTTPS quando :443 está no ar; senão HTTP.
  if (currentTLSPort === 443) {
    return `https://${useHost}/`;
  }
  if (currentTLSPort > 0) {
    return `https://${useHost}:${currentTLSPort}/`;
  }
  const base = port === 80 || port === 0
    ? `http://${useHost}/`
    : `http://${useHost}:${port}/`;
  return base;
}

async function doWebRestart() {
  const btn = $("#web-restart");
  if (btn) btn.disabled = true;
  try {
    const r = await fetch("/api/web/restart", { method: "POST" });
    const d = await r.json();
    if (r.ok && d.running) {
      toast(`Servidor web na porta ${d.actual_port}`);
    } else if (r.ok) {
      toast("Web reiniciado mas ainda parado: " + (d.error || "verifique porta 80"), 4000);
    } else {
      toast("Erro: " + (d.error || "falha"), 3000);
    }
    fetchStatus();
    renderSites();
  } catch {
    toast("Erro de conexao", 3000);
  }
  if (btn) btn.disabled = false;
}

async function doSystemRestartNetwork() {
  const btn = $("#sys-restart-network");
  if (btn) btn.disabled = true;
  const prev = btn ? btn.textContent : "";
  if (btn) btn.textContent = "Reiniciando rede…";
  try {
    const r = await fetch("/api/system/restart-network", { method: "POST" });
    const d = await r.json().catch(() => ({}));
    if (!r.ok) throw new Error(d.error || r.statusText);
    toast("Rede reiniciada");
    fetchStatus();
    if (typeof refreshNetworkPorts === "function") refreshNetworkPorts();
  } catch (e) {
    toast("Falha ao reiniciar rede: " + e.message, 5000);
  } finally {
    if (btn) {
      btn.disabled = false;
      btn.textContent = prev || "Reiniciar rede";
    }
  }
}

async function doSystemRestartAll() {
  if (!confirm("Reiniciar o Agent por completo?\n\nIsso encerra serviços órfãos e sobe o agentd de novo. O painel ficará offline por alguns segundos.")) {
    return;
  }
  const btn = $("#sys-restart-all");
  if (btn) btn.disabled = true;
  try {
    const r = await fetch("/api/system/restart", { method: "POST" });
    const d = await r.json().catch(() => ({}));
    if (!r.ok) throw new Error(d.error || r.statusText);
    toast(d.hint || "Reiniciando Agent…", 8000);
    // Aguarda o daemon voltar
    for (let i = 0; i < 40; i++) {
      await new Promise((res) => setTimeout(res, 1500));
      try {
        const ok = await fetch("/api/status", { cache: "no-store" });
        if (ok.ok) {
          toast("Agent de volta");
          fetchStatus();
          return;
        }
      } catch (_) { /* ainda caindo */ }
    }
    toast("Aguarde e recarregue o painel (http://127.0.0.1:9970)", 6000);
  } catch (e) {
    toast("Falha: " + e.message, 5000);
    if (btn) btn.disabled = false;
  }
}

async function addSite() {
  const host = $("#site-host").value.trim();
  const type = $("#site-type").value;
  const root = $("#site-root").value.trim();
  const upstream = $("#site-upstream").value.trim();
  if (!host) return;
  if (type === "static" && !root) return;
  if (type === "proxy" && !upstream) return;
  const btn = $("#site-add");
  btn.disabled = true;
  try {
    const payload = {host, type, enabled: true};
    if (type === "static") payload.root = root;
    if (type === "proxy") payload.upstream = upstream;
    const r = await fetch("/api/sites", {
      method: "POST",
      headers: {"Content-Type":"application/json"},
      body: JSON.stringify(payload),
    });
    if (r.ok) {
      $("#site-host").value = "";
      $("#site-root").value = "";
      $("#site-upstream").value = "";
      renderSites();
      toast("Site adicionado!");
    } else {
      const d = await r.json();
      toast("Erro: " + (d.error || "desconhecido"), 3000);
    }
  } catch { toast("Erro de rede", 3000); }
  btn.disabled = false;
}

async function deleteSite(host) {
  if (!confirm(`Remover site ${host}?`)) return;
  try {
    await fetch("/api/sites/" + encodeURIComponent(host), { method: "DELETE" });
    renderSites();
    toast("Site removido");
  } catch { toast("Erro ao remover", 3000); }
}

function escHtml(s) {
  return escapeHtml(String(s ?? ""));
}

async function refreshRegistry() {
  try {
    const [st, list] = await Promise.all([
      fetch("/api/registry/status", { credentials: "same-origin" }).then(r => r.json()),
      fetch("/api/registry", { credentials: "same-origin" }).then(r => r.json()),
    ]);
    const badge = $("#registry-gossip-badge");
    if (badge) {
      const g = st.gossip || {};
      if (g.running) {
        badge.textContent = `gossip ${g.peers || 0} · sync ${g.sync_events || 0}`;
      } else {
        badge.textContent = st.enabled ? "local" : "off";
      }
    }
    const box = $("#registry-list");
    if (!box) return;
    const domains = list.domains || [];
    if (!domains.length) {
      box.innerHTML = "<p class='muted'>Nenhum domínio no ledger local ainda.</p>";
      return;
    }
    box.innerHTML = domains.map(d => {
      const addrs = [].concat(d.aaaa || [], d.a || []).join(", ") || "—";
      return `<div class="kv"><span class="mono">${escHtml(d.domain)}</span><b class="mono" style="font-size:11px;word-break:break-all">${escHtml(addrs)}</b></div>`;
    }).join("");
  } catch {
    if ($("#registry-list")) $("#registry-list").innerHTML = "<p class='muted'>Registry indisponível</p>";
  }
}

async function registryRegister() {
  const domain = $("#registry-domain")?.value?.trim();
  const msg = $("#registry-msg");
  if (msg) { msg.style.display = "none"; msg.textContent = ""; msg.style.color = ""; }
  if (!domain) { toast("Informe o domínio .bl ou .lo"); return; }
  try {
    const r = await fetch("/api/registry/register", {
      method: "POST",
      credentials: "same-origin",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ domain }),
    });
    const d = await r.json();
    if (!r.ok || d.ok === false) throw new Error(d.error || "falha no registro");
    toast("Domínio registrado — AAAA Ygg publicado no ledger");
    if (msg) {
      msg.style.display = "block";
      msg.textContent = d.hint || "OK";
    }
    refreshRegistry();
  } catch (e) {
    if (msg) {
      msg.style.display = "block";
      msg.style.color = "var(--red)";
      msg.textContent = String(e.message || e);
    }
    toast("Erro: " + (e.message || e), 4000);
  }
}

async function registrySync() {
  const msg = $("#registry-msg");
  if (msg) {
    msg.style.display = "block";
    msg.style.color = "";
    msg.textContent = "sincronizando…";
  }
  try {
    const r = await fetch("/api/registry/sync", { method: "POST", credentials: "same-origin" });
    const d = await r.json();
    if (!r.ok) throw new Error(d.error || "falha no sync");
    const g = d.gossip || {};
    let line = `peers=${d.peers ?? g.peers ?? 0} · aplicados=${d.applied ?? 0} · tentados=${d.tried ?? 0} · sync_events=${g.sync_events ?? 0}`;
    if (Array.isArray(d.errors) && d.errors.length) {
      line += " — " + d.errors[0];
    }
    if (msg) {
      msg.style.display = "block";
      msg.style.color = (d.connected > 0 || d.applied > 0) ? "" : "var(--orange, #c60)";
      msg.textContent = line;
    }
    toast(d.connected > 0
      ? `Sync: ${d.applied || 0} novos · ${d.connected} peers`
      : "Nenhum Agent peer encontrado", 3500);
    refreshRegistry();
  } catch (e) {
    toast("Erro sync: " + (e.message || e), 4000);
    if (msg) {
      msg.style.display = "block";
      msg.style.color = "var(--red)";
      msg.textContent = String(e.message || e);
    }
  }
}

async function doWebEnable80() {
  const btn = $("#web-enable-80");
  if (!confirm("Ativar portas 80 e 443 (cap_net_bind_service)? Será pedida senha root. O agente reinicia automaticamente.")) return;
  const orig = btn.textContent;
  btn.disabled = true;
  btn.textContent = "aplicando...";
  try {
    const r = await fetch("/api/web/enable-80", { method: "POST" });
    btn.textContent = r.ok ? "reiniciando..." : "erro \u2717";
    btn.style.color = r.ok ? "var(--green)" : "var(--red)";
    if (r.ok) {
      setTimeout(() => location.reload(), 3500);
      return;
    }
  } catch {
    btn.textContent = "erro \u2717";
    btn.style.color = "var(--red)";
  }
  setTimeout(() => { btn.textContent = orig; btn.style.color = ""; btn.disabled = false; }, 3000);
}

async function serviceAction(svc, act) {
  const btn = document.querySelector(`button[data-svc="${svc}"][data-act="${act}"]`);
  if (btn) btn.disabled = true;
  try {
    await fetch(`/api/service/${svc}/${act}`, { method: "POST" });
  } finally {
    setTimeout(() => { if (btn) btn.disabled = false; }, 800);
    fetchStatus();
  }
}

async function doP2PReconnect() {
  const btn = $("#p2p-reconnect");
  if (!btn) return;
  const orig = btn.textContent;
  btn.disabled = true;
  btn.textContent = "conectando…";
  try {
    const r = await fetch("/api/p2p/restart", { method: "POST" });
    const d = await r.json();
    if (!r.ok || !d.ok) throw new Error(d.error || "falha ao reconectar");
    toast(d.message || (d.connected ? "P2P conectado" : "P2P reiniciado"));
    refreshScraperInfo();
  } catch (e) {
    toast("Erro P2P: " + (e.message || e), 4000);
  } finally {
    btn.disabled = false;
    btn.textContent = orig;
  }
}

async function saveConfig() {
  const cfg = { ...(currentConfig || {}) };
  cfg.node = { name: $("#cfg-node-name").value.trim() };
  cfg.yggdrasil = {
    ...cfg.yggdrasil,
    mode: $("#cfg-ygg-mode").value,
    external_binary: $("#cfg-ygg-ext").value.trim(),
    peers: $("#cfg-ygg-peers").value.split("\n").map(s=>s.trim()).filter(Boolean),
  };
  cfg.dns = {
    ...cfg.dns,
    enabled: cfg.dns?.enabled !== false,
    mode: cfg.dns?.mode || "local",
    listen: cfg.dns?.listen || "127.0.0.1",
    port: cfg.dns?.port || 5333,
    upstream: $("#cfg-dns-upstream").value.split(",").map(s=>s.trim()).filter(Boolean),
    search_domains: $("#cfg-dns-tlds").value.split(",").map(s=>s.trim()).filter(Boolean),
  };
  cfg.scraper = {
    ...cfg.scraper,
    enabled: $("#cfg-scraper-enabled").checked,
    max_concurrent: parseInt($("#cfg-scraper-concurrent").value, 10) || 3,
    max_depth: parseInt($("#cfg-scraper-depth").value, 10) || 3,
    default_schedule_days: parseInt($("#cfg-scraper-schedule").value, 10),
  };
  const r = await fetch("/api/config", { method: "PUT", headers: {"Content-Type":"application/json"}, body: JSON.stringify(cfg) });
  if (r.ok) configDirty = false;
  return r.ok;
}

async function doYggPriv() {
  const b = $("#ygg-priv");
  if (!confirm("Conceder privil\u00e9gio de TUN (cap_net_admin) ao Yggdrasil? Ser\u00e1 pedida senha (root).")) return;
  const orig = b.textContent; b.disabled = true; b.textContent = "aplicando...";
  try {
    const r = await fetch("/api/yggdrasil/setup-priv", { method: "POST" });
    b.textContent = r.ok ? "feito \u2713" : "erro \u2717";
    b.style.color = r.ok ? "var(--green)" : "var(--red)";
  } catch { b.textContent = "erro \u2717"; b.style.color = "var(--red)"; }
  setTimeout(() => { b.textContent = orig; b.style.color = ""; b.disabled = false; fetchStatus(); }, 2500);
}

async function doDNS(action) {
  const btn = action === "enable-system" ? $("#dns-enable") : $("#dns-disable");
  const win = /win/i.test(navigator.platform || "") || /Windows/i.test(navigator.userAgent || "");
  if (!confirm(dnsProfileApplied && win
    ? (action === "enable-system"
      ? "Voltar a abrir os sites .bl e .lo neste computador?"
      : "Desativar? Os sites .bl e .lo deixam de abrir neste computador até você ativar de novo.")
    : action === "enable-system"
    ? (win
      ? "Ativar DNS no sistema (Windows)? O Agent precisa estar como Administrador: CoreDNS na porta 53 + regra NRPT para .bl/.lo."
      : "Ativar DNS no sistema? Ser\u00e1 pedida senha (root) para: setcap no coredns e integra\u00e7\u00e3o do resolvedor.")
    : "Desativar DNS do sistema e restaurar configura\u00e7\u00e3o original?")) return;
  btn.disabled = true;
  const orig = btn.textContent;
  btn.textContent = "aplicando...";
  try {
    const r = await fetch("/api/dns/" + action, { method: "POST" });
    btn.textContent = r.ok ? "feito \u2713" : "erro \u2717";
    btn.style.color = r.ok ? "var(--green)" : "var(--red)";
  } catch {
    btn.textContent = "erro \u2717"; btn.style.color = "var(--red)";
  }
  setTimeout(() => { btn.textContent = orig; btn.style.color = ""; fetchStatus(); }, 2500);
}

/* Logs — DOM só na aba Logs (EventSource contínuo travava o WebView). */
function appendLog(e) {
  logLines.push(e);
  if (logLines.length > 300) logLines.shift();
  const logsTab = document.getElementById("tab-logs");
  if (!logsTab?.classList.contains("active")) return;
  if (document.visibilityState === "hidden") return;
  if (logFilter && e.source !== logFilter) return;
  paintLogLine(e);
}

function paintLogLine(e) {
  const el = document.createElement("span");
  el.className = "log-line " + e.level;
  const t = new Date(e.time).toLocaleTimeString("pt-BR");
  el.innerHTML = `<span class="t">${t}</span> <span class="src">[${e.source}]</span> ${escapeHtml(e.message)}`;
  const pre = $("#log");
  if (!pre) return;
  pre.appendChild(el);
  while (pre.children.length > 300) pre.removeChild(pre.firstChild);
  if ($("#log-autoscroll")?.checked) pre.scrollTop = pre.scrollHeight;
}

function renderLogView() {
  const pre = $("#log");
  if (!pre) return;
  pre.innerHTML = "";
  logLines.filter(l => !logFilter || l.source === logFilter).forEach(paintLogLine);
}

function refreshLogSources() {
  const sel = $("#log-source");
  if (!sel) return;
  const cur = sel.value;
  const seen = new Set();
  logLines.forEach(e => seen.add(e.source));
  const opts = ["", ...Array.from(seen).sort()];
  if (opts.length + "" === sel.options.length + "" && Array.from(sel.options).every((o,i)=>o.value === (opts[i]||""))) return;
  sel.innerHTML = "";
  opts.forEach(v => {
    const o = document.createElement("option");
    o.value = v; o.textContent = v || "todos";
    sel.appendChild(o);
  });
  sel.value = cur;
}

function connectLogs() {
  if (logStream) {
    try { logStream.close(); } catch {}
    logStream = null;
  }
  logStream = new EventSource("/api/logs/stream");
  logStream.onmessage = (ev) => {
    try { appendLog(JSON.parse(ev.data)); } catch {}
  };
  logStream.onerror = () => {
    try { logStream.close(); } catch {}
    logStream = null;
    if (logReconnectTimer) return;
    logReconnectTimer = setTimeout(() => {
      logReconnectTimer = null;
      connectLogs();
    }, 5000);
  };
}

async function loadRecent() {
  try {
    const r = await fetch("/api/logs/recent?n=100");
    const arr = await r.json();
    arr.forEach(e => {
      logLines.push(e);
      if (logLines.length > 300) logLines.shift();
    });
  } catch {}
}

/* Identity */
async function doExportIdentity() {
  try {
    const r = await fetch("/api/yggdrasil/identity");
    const d = await r.json();
    if (d.private_key) {
      $("#ygg-export-key").value = d.private_key;
      openModal("modal-export");
    } else {
      toast("Erro: identidade n\u00e3o dispon\u00edvel", 3000);
    }
  } catch {
    toast("Erro ao exportar identidade", 3000);
  }
}

async function doImportIdentity() {
  const key = $("#ygg-import-key").value.trim();
  if (!key) { toast("Cole a chave privada primeiro"); return; }
  if (!confirm("Importar nova identidade? O Yggdrasil ser\u00e1 reiniciado e o endere\u00e7o IPv6 ser\u00e1 alterado. Os sites .bl que usam o endere\u00e7o antigo ficar\u00e3o inacess\u00edveis at\u00e9 apontarem para o novo.")) return;
  try {
    const r = await fetch("/api/yggdrasil/identity", {
      method: "POST",
      headers: {"Content-Type":"application/json"},
      body: JSON.stringify({ private_key: key }),
    });
    if (r.ok) {
      toast("Identidade importada! Yggdrasil reiniciando...", 3000);
      closeModal("modal-import");
      setTimeout(fetchStatus, 3000);
    } else {
      const d = await r.json();
      toast("Erro: " + (d.error || "desconhecido"), 3000);
    }
  } catch {
    toast("Erro de rede", 3000);
  }
}

/* Event delegation */
document.addEventListener("click", (ev) => {
  const b = ev.target.closest("button[data-svc]");
  if (b) { serviceAction(b.dataset.svc, b.dataset.act); return; }
  if (ev.target.id === "dns-enable") doDNS("enable-system");
  if (ev.target.id === "dns-disable") doDNS("disable-system");
  if (ev.target.id === "cfg-save") {
    saveConfig().then(ok => {
      const btn = $("#cfg-save");
      const orig = btn.textContent;
      btn.textContent = ok ? "salvo \u2713" : "erro \u2717";
      btn.style.color = ok ? "var(--green)" : "var(--red)";
      if (ok) toast("Configura\u00e7\u00e3o salva!");
      setTimeout(() => { btn.textContent = orig; btn.style.color = ""; }, 1500);
      fetchStatus();
    });
  }
  if (ev.target.id === "log-clear") { $("#log").innerHTML = ""; logLines.length = 0; }
  if (ev.target.id === "ygg-priv") doYggPriv();
  if (ev.target.id === "ygg-export") doExportIdentity();
  if (ev.target.id === "ygg-import") openModal("modal-import");
  if (ev.target.id === "ygg-import-confirm") doImportIdentity();
  if (ev.target.id === "couch-copy-pass") {
    const pass = $("#couch-admin-pass")?.dataset.secret;
    if (pass) copyText(pass);
    return;
  }
  if (ev.target.id === "couch-regen-pass") {
    regenerateCouchPassword();
    return;
  }
  if (ev.target.id === "ygg-copy-btn" && yggAddr) copyText(yggAddr);
  if (ev.target.id === "ygg-export-copy") {
    const key = $("#ygg-export-key").value;
    if (key) copyText(key);
  }
  if (ev.target.id === "site-add") addSite();
  if (ev.target.id === "registry-register") registryRegister();
  if (ev.target.id === "registry-sync") registrySync();
  if (ev.target.id === "ports-refresh") refreshNetworkPorts();
  if (ev.target.id === "registry-refresh") refreshRegistry();
  if (ev.target.id === "web-enable-80") doWebEnable80();
  if (ev.target.id === "web-restart") doWebRestart();
  if (ev.target.id === "sys-restart-network") doSystemRestartNetwork();
  if (ev.target.id === "sys-restart-all") doSystemRestartAll();
  if (ev.target.id === "ca-refresh") refreshCAStatus();
  if (ev.target.id === "ca-install-trust") {
    (async () => {
      try {
        const r = await fetch("/api/ca/install-trust", { method: "POST" });
        const j = await r.json().catch(() => ({}));
        if (!r.ok) throw new Error(j.error || r.statusText);
        const bits = [];
        if (j.system_trust_installed) bits.push("SO");
        else if (j.system_warning) bits.push("SO falhou");
        if (Array.isArray(j.browsers) && j.browsers.length) bits.push(`NSS×${j.browsers.length}`);
        else if (j.browsers_warning) bits.push("NSS pendente");
        if (Array.isArray(j.apps) && j.apps.length) bits.push(`IDEs/CLIs×${j.apps.length}`);
        toast("CA: " + (bits.join(" + ") || "ok") + " — reinicie navegadores e IDEs", 6000);
        refreshCAStatus();
      } catch (e) {
        toast("Falha ao instalar CA: " + e.message, 4000);
      }
    })();
  }
  if (ev.target.id === "ca-renew") {
    (async () => {
      const btn = ev.target;
      const prev = btn.textContent;
      btn.disabled = true;
      btn.textContent = "Renovando…";
      try {
        const r = await fetch("/api/ca/renew", { method: "POST" });
        const j = await r.json().catch(() => ({}));
        if (!r.ok) throw new Error(j.error || r.statusText);
        if (j.leaf_ca_signed !== true && j.tls_mode !== "ca") {
          throw new Error(j.error || "leaf ainda self-signed — registry emissor offline?");
        }
        toast("Certificado CA aplicado");
        fetchStatus();
        refreshCAStatus();
      } catch (e) {
        toast("Falha ao renovar: " + e.message, 6000);
        refreshCAStatus();
      } finally {
        btn.disabled = false;
        btn.textContent = prev;
      }
    })();
  }
  if (ev.target.id === "scraper-add-url") addScraperURL();
  if (ev.target.id === "scraper-clear-queue") clearScraperQueue();
  if (ev.target.id === "scraper-refresh-results") refreshScraperInfo();
  if (ev.target.id === "scraper-sites-refresh") refreshScrapedSites();
  const delSite = ev.target.closest(".scraper-del-site");
  if (delSite) {
    deleteScrapedSite(delSite.dataset.hostname);
    return;
  }
  if (ev.target.closest(".scraper-del-legacy")) {
    deleteLegacyScrapingDB();
    return;
  }
  const delDoc = ev.target.closest(".scraper-del-doc");
  if (delDoc) {
    deleteScraperDoc(delDoc.dataset.docId);
    return;
  }
  if (ev.target.id === "ext-open-store") openChromeWebStore();
  if (ev.target.id === "account-register") accountRegister();
  if (ev.target.id === "account-login") accountLogin();
  if (ev.target.id === "account-logout") accountLogout();
  if (ev.target.id === "account-export") accountExport();
  if (ev.target.id === "account-import") accountImport();
  if (ev.target.id === "account-refresh") refreshAccountInfo();
  if (ev.target.id === "setup-register") setupRegister();
  if (ev.target.id === "setup-import") setupImport();
  if (ev.target.id === "gate-login") gateLogin();
  if (ev.target.id === "gate-import") gateImport();
  if (ev.target.id === "wait-import") waitImport();
  if (ev.target.id === "wait-repair") repairDatabase();
  if (ev.target.id === "gate-new-account") gateNewAccount();
  if (ev.target.id === "ext-launch-chrome") launchExtension("chrome");
  if (ev.target.id === "ext-launch-firefox") launchExtension("firefox");
  if (ev.target.id === "ext-shortcut-chrome") createChromeShortcut();
  if (ev.target.id === "ext-open-chrome-dir") openExtensionDir("chrome");
  if (ev.target.id === "ext-refresh-info") refreshExtensionInfo();
  if (ev.target.id === "p2p-reconnect") doP2PReconnect();
  if (ev.target.id === "p2p-cfg-save-simple") saveP2PConfigSimple();
  if (ev.target.id === "p2p-cfg-save-advanced") saveP2PConfigAdvanced();
  if (ev.target.id === "p2p-cfg-reset") resetP2PConfig();
  if (ev.target.id === "p2p-cfg-reload") loadP2PConfig(true);
  if (ev.target.id === "scraper-cfg-save") {
    saveConfig().then(ok => {
      const btn = $("#scraper-cfg-save");
      const orig = btn.textContent;
      btn.textContent = ok ? "salvo \u2713" : "erro \u2717";
      btn.style.color = ok ? "var(--green)" : "var(--red)";
      if (ok) toast("Configura\u00e7\u00e3o do scraper salva!");
      setTimeout(() => { btn.textContent = orig; btn.style.color = ""; }, 1500);
      fetchStatus();
    });
  }
  if (ev.target.id === "autostart-disable") doAutostart(false);
  if (ev.target.id === "upd-check") doUpdateCheck();
  if (ev.target.id === "upd-download") doUpdateDownload();
  if (ev.target.id === "upd-install") doUpdateInstall();
  if (ev.target.id === "update-banner-install") doUpdateInstall();
  if (ev.target.id === "update-banner-dismiss") {
    updateDismissed = true;
    $("#update-banner").style.display = "none";
  }
});

$("#log-source")?.addEventListener("change", (e) => {
  logFilter = e.target.value;
  renderLogView();
});

$("#site-type")?.addEventListener("change", (e) => {
  const type = e.target.value;
  $("#site-root").style.display = type === "static" ? "block" : "none";
  $("#site-upstream").style.display = type === "proxy" ? "block" : "none";
});

const updateStateLabel = (st) => ({
  idle: "aguardando",
  checking: "verificando…",
  downloading: "baixando…",
  ready: "pronto para instalar",
  installing: "instalando…",
  done: "concluído",
  error: "erro",
}[st] || st);

function renderUpdateUI(u) {
  if (!u || updateBusy) return;
  lastUpdateStatus = u;
  const cur = $("#upd-current");
  if (cur) cur.textContent = u.current || "—";
  const lc = $("#upd-last-check");
  if (lc) lc.textContent = u.last_check ? new Date(u.last_check).toLocaleString() : "—";
  const st = $("#upd-state");
  if (st) st.textContent = updateStateLabel(u.state);
  const progWrap = $("#upd-progress-wrap");
  const prog = $("#upd-progress");
  const progBar = $("#upd-progress-bar");
  if (progWrap && prog) {
    const show = u.state === "downloading" || u.state === "installing" ||
      (u.progress > 0 && u.progress < 100);
    progWrap.style.display = show ? "block" : "none";
    const pct = u.progress || 0;
    prog.textContent = `${pct}%`;
    if (progBar) {
      progBar.value = pct;
      progBar.max = 100;
    }
  }
  const msg = $("#upd-message");
  if (msg) {
    if (u.error) {
      msg.textContent = u.error;
      msg.style.color = "var(--red)";
    } else if (u.state === "downloading") {
      msg.textContent = `Baixando atualização… ${u.progress || 0}%`;
      msg.style.color = "var(--accent)";
    } else if (u.state === "installing") {
      msg.textContent = "Instalando atualização (senha admin)…";
      msg.style.color = "var(--accent)";
    } else if (u.available) {
      msg.textContent = `Nova versão ${u.latest} disponível.`;
      msg.style.color = "var(--amber)";
    } else if (u.state === "done") {
      msg.textContent = "Atualização instalada. Reinicie o app desktop se necessário.";
      msg.style.color = "var(--green)";
    } else {
      msg.textContent = "Você está na versão mais recente.";
      msg.style.color = "";
    }
  }
  const notes = $("#upd-notes");
  if (notes) {
    if (u.notes && u.available) {
      notes.textContent = u.notes;
      notes.style.display = "block";
    } else {
      notes.style.display = "none";
    }
  }
  const portable = $("#upd-portable-hint");
  const link = $("#upd-release-link");
  if (portable) {
    const showPortable = u.available && !u.can_install;
    portable.style.display = showPortable ? "block" : "none";
    if (link && u.release_url) link.href = u.release_url;
  }
  const btnCheck = $("#upd-check");
  const btnDl = $("#upd-download");
  const btnInst = $("#upd-install");
  const busy = ["checking", "downloading", "installing"].includes(u.state);
  if (btnCheck) btnCheck.disabled = busy;
  if (btnDl) btnDl.disabled = busy || !u.available || !u.can_install || u.state === "ready";
  if (btnInst) btnInst.disabled = busy || !u.available || !u.can_install;
  const banner = $("#update-banner");
  const bannerVer = $("#update-banner-ver");
  if (banner && bannerVer) {
    const showBanner = u.available && !updateDismissed && u.state !== "installing" && u.state !== "done";
    banner.style.display = showBanner ? "flex" : "none";
    if (showBanner) bannerVer.textContent = u.latest || "";
  }
}

async function refreshUpdateStatus() {
  if (updateBusy) return;
  try {
    const r = await fetch("/api/update/status");
    if (!r.ok) return;
    const u = await r.json();
    renderUpdateUI(u);
  } catch {
    // painel pode estar sem updater em builds antigos
  }
}

async function doUpdateCheck() {
  updateBusy = true;
  renderUpdateUI({ ...(lastUpdateStatus || {}), state: "checking" });
  try {
    const r = await fetch("/api/update/check", { method: "POST" });
    const u = await r.json();
    updateBusy = false;
    renderUpdateUI(u);
    if (u.error) toast(u.error);
    else toast(u.available ? `Versão ${u.latest} disponível` : "Sem atualizações");
  } catch (e) {
    updateBusy = false;
    toast("Erro ao verificar atualizações");
  }
}

async function doUpdateDownload() {
  updateBusy = true;
  renderUpdateUI({ ...(lastUpdateStatus || {}), state: "downloading", progress: 0 });
  const poll = setInterval(refreshUpdateStatus, 500);
  try {
    const r = await fetch("/api/update/download", { method: "POST" });
    const u = await r.json();
    updateBusy = false;
    clearInterval(poll);
    if (!r.ok) {
      toast(u.error || "Falha no download");
      await refreshUpdateStatus();
      return;
    }
    renderUpdateUI(u);
    toast("Pacote baixado");
  } catch {
    updateBusy = false;
    clearInterval(poll);
    toast("Erro no download");
  }
}

async function waitForAgentVersion(expected, maxMs = 90000) {
  const start = Date.now();
  while (Date.now() - start < maxMs) {
    try {
      const r = await fetch("/api/version");
      if (r.ok) {
        const v = await r.json();
        if (v.version && (!expected || v.version !== expected)) {
          $("#version").textContent = `BuscaLogo Agent v${v.version}`;
          return v.version;
        }
      }
    } catch { /* daemon reiniciando */ }
    await new Promise((res) => setTimeout(res, 2000));
  }
  return null;
}

async function doUpdateInstall() {
  if (!confirm("Instalar atualização agora? Será solicitada sua senha de administrador.")) return;
  const prevVersion = lastUpdateStatus?.current || "";
  updateBusy = true;
  renderUpdateUI({ ...(lastUpdateStatus || {}), state: "installing" });
  try {
    const r = await fetch("/api/update/install", { method: "POST" });
    const u = await r.json();
    if (!r.ok) {
      updateBusy = false;
      toast(u.error || "Falha na instalação");
      await refreshUpdateStatus();
      return;
    }
    renderUpdateUI(u);
    toast("Atualização instalada — reiniciando serviços…");
    const newVer = await waitForAgentVersion(prevVersion);
    updateBusy = false;
    if (newVer) {
      toast(`Versão ${newVer} ativa`);
      updateDismissed = true;
      $("#update-banner").style.display = "none";
    } else {
      toast("Reinício em andamento — aguarde alguns segundos");
    }
    await refreshUpdateStatus();
    fetchStatus();
  } catch {
    updateBusy = false;
    toast("Erro na instalação");
  }
}

// Gate primeiro: sem login o painel fica bloqueado
document.body.classList.add("setup-locked");
bootAccountGate().then(() => {
  fetchStatus();
  fetchDNSStatus();
  refreshRegistry();
  if (dnsProfileApplied) return; // sites e extensão não existem no perfil só-DNS
  renderSites();
  refreshExtensionInfo();
});
document.querySelectorAll("[id^='cfg-']").forEach(el => {
  el.addEventListener("input", markConfigDirty);
  el.addEventListener("change", markConfigDirty);
});
["p2p-simple-enabled", "p2p-simple-urls", "p2p-simple-max-results", "p2p-config-yaml"].forEach(id => {
  const el = document.getElementById(id);
  if (!el) return;
  el.addEventListener("input", markP2PConfigDirty);
  el.addEventListener("change", markP2PConfigDirty);
});
setInterval(() => {
  if (document.visibilityState === "hidden") return;
  fetchStatus();
}, 10000);
setInterval(() => {
  if (document.visibilityState === "hidden") return;
  const scraperTab = document.getElementById("tab-scraper");
  if (!scraperTab?.classList.contains("active")) return;
  const now = Date.now();
  if (now - lastScraperPollAt < 25000) return;
  lastScraperPollAt = now;
  refreshScraperInfo();
}, 8000);
setInterval(() => {
  if (document.visibilityState === "hidden") return;
  refreshUpdateStatus();
}, 45000);
setInterval(() => {
  if (document.visibilityState === "hidden") return;
  fetchDNSStatus();
}, 45000);
loadRecent().then(connectLogs);

$("#dns-upstream-add").addEventListener("click", addUpstream);
$("#dns-upstream-input").addEventListener("keydown", e => { if (e.key === "Enter") addUpstream(); });
$("#dns-external").addEventListener("click", toggleDNSExternal);
$("#dns-ygg-copy").addEventListener("click", () => {
  const addr = $("#dns-ygg-addr").textContent;
  if (addr) copyText(addr);
});
