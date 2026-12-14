"use strict";
// Cloud Sync page, step 3: link a new financial year's Tally company to a
// company WholeFlow already has. Uses $, esc, fmtDate and syncApi of app.js.

const link = { tallyId: null, name: "", companies: [], preview: null };

const linkMoney = (paise) => paise === 0 ? "0.00" : `${(Math.abs(paise) / 100).toLocaleString("en-IN", { minimumFractionDigits: 2 })} ${paise > 0 ? "Dr" : "Cr"}`;
const linkBusy = (text) => { const el = $("#linkResult"); if (el) el.textContent = text; };
const linkError = (e) => { const el = $("#linkResult"); if (el) el.innerHTML = `<span class="tag bad">not linked</span> ${esc(e.message)}`; };

async function openLink(tallyId, name) {
  Object.assign(link, { tallyId, name, companies: [], preview: null });
  const panel = $("#linkPanel");
  panel.innerHTML = `<p class="muted">Loading the WholeFlow companies…</p>`;
  try {
    const r = await syncApi("GET", "/api/sync/link/companies");
    link.companies = r.companies.filter((c) => c.tally_company_id !== tallyId);
  } catch (e) { panel.innerHTML = `<div class="alert error">${esc(e.message)}</div>`; return; }
  if (!link.companies.length) {
    panel.innerHTML = `<div class="alert warn">WholeFlow has no other company to link to yet. Tick this company to sync it as a new one.</div>`;
    return;
  }
  panel.innerHTML = `
    <h3>Link “${esc(name)}” to an existing company</h3>
    <p class="small muted">Use this when Tally made a new company for a new financial year (for example with Split Company Data). Past transactions, visits, sites and staff access stay, and it still counts as one company in your plan.</p>
    <p class="small muted">Before linking, open the old company in Tally and run <strong>Sync now</strong> once more: after linking it is no longer read.</p>
    <label><span class="l">It continues</span><select id="linkTarget"><option value="">Choose the company…</option>${link.companies.map((c) => `<option value="${esc(c.id)}">${esc(c.company_name)}</option>`).join("")}</select></label>
    <div class="row"><button id="linkCheck" class="primary">Compare shops</button><button id="linkCancel">Cancel</button><span id="linkResult" class="small"></span></div>
    <div id="linkReview"></div>`;
  $("#linkCancel").onclick = () => { panel.innerHTML = ""; };
  $("#linkTarget").onchange = () => { link.preview = null; $("#linkReview").innerHTML = ""; linkBusy(""); };
  $("#linkCheck").onclick = previewLink;
  panel.scrollIntoView({ behavior: "smooth", block: "nearest" });
}

async function previewLink() {
  const companyId = $("#linkTarget").value;
  if (!companyId) { linkBusy("Choose the company it continues."); return; }
  linkBusy("Reading the new company from Tally and comparing shops…");
  $("#linkCheck").disabled = true;
  $("#linkReview").innerHTML = "";
  try {
    const p = await syncApi("POST", "/api/sync/link/preview", { tallyId: link.tallyId, companyId });
    if ($("#linkTarget")?.value !== companyId) return; // another company was chosen meanwhile
    link.preview = p;
    linkBusy("");
    renderLinkReview();
  } catch (e) { linkError(e); }
  finally { if ($("#linkCheck")) $("#linkCheck").disabled = false; }
}

// The choices for one ledger: its candidates, then every other shop without a match.
function linkChoice(ledger, candidates) {
  const left = new Map(link.preview.left.map((s) => [s.id, s]));
  const label = (s) => `${esc(s.name)} · ${linkMoney(s.closing)}`;
  const likely = candidates.filter((c) => left.has(c.shop_id));
  const others = link.preview.left.filter((s) => !likely.some((c) => c.shop_id === s.id));
  return `<select class="linkPick" data-id="${esc(ledger.id)}">
    ${likely.length ? `<option value="?">Decide…</option>` : ""}
    <option value="">New shop (not in the old year)</option>
    ${likely.length ? `<optgroup label="Likely">${likely.map((c) => `<option value="${esc(c.shop_id)}">${label(left.get(c.shop_id))} — ${esc(c.reason)}</option>`).join("")}</optgroup>` : ""}
    ${others.length ? `<optgroup label="Other shops of the old year">${others.map((s) => `<option value="${esc(s.id)}">${label(s)}</option>`).join("")}</optgroup>` : ""}
  </select>`;
}

function renderLinkReview() {
  const p = link.preview;
  const rows = (list) => list.map(([l, c]) => `<tr><td><strong>${esc(l.name)}</strong><div class="small muted">${esc([l.gstin, ...(l.phones || [])].filter(Boolean).join(" · "))}</div></td><td class="num">${linkMoney(l.opening)}</td><td>${linkChoice(l, c)}</td></tr>`).join("");
  const table = (list) => `<div class="table-wrap"><table><thead><tr><th>Shop in the new company</th><th class="num">Opening balance</th><th>Is this shop</th></tr></thead><tbody>${rows(list)}</tbody></table></div>`;
  const diffs = p.differences;
  $("#linkReview").innerHTML = `
    <dl class="kv">
      <dt>Starts on</dt><dd>${fmtDate(p.starts_on)}</dd>
      <dt>History kept</dt><dd>${p.transactions_kept} transactions before that day</dd>
      ${p.transactions_replaced ? `<dt>Replaced</dt><dd>${p.transactions_replaced} transactions from that day on in the old company; the new company's are used instead</dd>` : ""}
      <dt>Matched shops</dt><dd>${p.certain.length}</dd>
    </dl>
    ${p.separate_copy ? `<div class="alert warn">“${esc(link.name)}” is already synced as a separate company. That copy is removed and read again from Tally as part of “${esc(p.company_name)}”.</div>` : ""}
    ${diffs.length ? `<div class="alert warn"><strong>${diffs.length} matched shops have a different opening balance</strong> than WholeFlow's balance at the end of the old year. Usually the old company was not synced after its last entries: sync it once more, then compare again. If you link anyway, today's balances are right, but the difference shows in the oldest opening balance.
      <details><summary>Show</summary><table><thead><tr><th>Shop</th><th class="num">End of old year</th><th class="num">New opening</th></tr></thead><tbody>${diffs.map((d) => `<tr><td>${esc(d.name)}</td><td class="num">${linkMoney(d.closing)}</td><td class="num">${linkMoney(d.opening)}</td></tr>`).join("")}</tbody></table></details></div>` : ""}
    ${p.review.length ? `<h3>Check these ${p.review.length}</h3><p class="small muted">They look like a shop of the old year, but not for certain.</p>${table(p.review.map((r) => [r.ledger, r.candidates]))}` : ""}
    ${p.new.length ? `<details><summary>${p.new.length} new shops</summary><p class="small muted">Nothing like them in the old year. If one is an old shop under another name, choose it.</p>${table(p.new.map((l) => [l, []]))}</details>` : ""}
    <div id="linkLeft"></div>
    <div class="row"><button id="linkApply" class="primary">Link companies</button></div>`;
  for (const el of document.querySelectorAll("select.linkPick")) el.onchange = updateLinkState;
  $("#linkApply").onclick = applyLink;
  updateLinkState();
}

function linkDecisions() {
  return Object.fromEntries([...document.querySelectorAll("select.linkPick")].filter((el) => el.value !== "?").map((el) => [el.dataset.id, el.value]));
}

// Shops of the old year nobody chose are archived; the button waits for every decision.
function updateLinkState() {
  const chosen = Object.values(linkDecisions()).filter(Boolean);
  const twice = chosen.some((id, i) => chosen.indexOf(id) !== i);
  const open = [...document.querySelectorAll("select.linkPick")].filter((el) => el.value === "?").length;
  const left = link.preview.left.filter((s) => !chosen.includes(s.id));
  const owing = left.filter((s) => s.closing !== 0);
  $("#linkLeft").innerHTML = left.length ? `<details ${owing.length ? "open" : ""}><summary>${left.length} shops only in the old year${owing.length ? `, ${owing.length} with a balance` : ""}</summary>
    <p class="small muted">They are hidden from the apps after linking.</p>
    <ul class="small">${[...owing, ...left.filter((s) => s.closing === 0)].map((s) => `<li>${esc(s.name)} · ${linkMoney(s.closing)}</li>`).join("")}</ul></details>` : "";
  $("#linkApply").disabled = open > 0 || twice;
  linkBusy(open ? `${open} still to decide.` : twice ? "One shop is chosen twice." : "");
}

async function applyLink() {
  const target = link.companies.find((c) => c.id === $("#linkTarget").value);
  if (!confirm(`Link “${link.name}” to “${target.company_name}”?\n\nFrom now on “${link.name}” is synced and the old Tally company becomes history. This cannot be undone here.`)) return;
  $("#linkApply").disabled = true;
  linkBusy("Linking…");
  try {
    const r = await syncApi("POST", "/api/sync/link", { tallyId: link.tallyId, companyId: target.id, decisions: linkDecisions() });
    await renderSyncMain();
    $("#linkPanel").innerHTML = `<div class="alert ok"><strong>Linked.</strong> ${r.already ? "It was linked before." : `${r.matched} shops matched, ${r.archived} kept as history only.`} The new year is being synced now.</div>`;
  } catch (e) {
    linkError(e);
    if ($("#linkApply")) $("#linkApply").disabled = false;
  }
}
