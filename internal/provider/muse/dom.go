// Portions adapted from https://github.com/www222fff/muse2api (MIT License, commit e316a463756422d078cd30e493306ed86247e3a9).
package muse

import (
	"encoding/json"
	"fmt"
)

var (
	domLoginHints = []string{"log in", "sign in", "create an account", "use another account"}
	domQuotaHints = []string{"out of credits", "usage limit", "limit reached", "token limit"}
	domStallHints = []string{"Still sending", "Connecting..."}
)

type domPageState struct {
	Ready    bool   `json:"ready"`
	HasInput bool   `json:"hasInput"`
	Path     string `json:"path"`
	Head     string `json:"head"`
}

type domAttachment struct {
	TID  string `json:"tid"`
	Kind string `json:"kind"`
	Src  string `json:"src"`
	W    int    `json:"w"`
	H    int    `json:"h"`
}

type domChatState struct {
	AgentCount  int             `json:"agentCount"`
	LastText    string          `json:"lastText"`
	Generating  bool            `json:"generating"`
	Approval    bool            `json:"approval"`
	Attachments []domAttachment `json:"attachments"`
	Tail        string          `json:"tail"`
}

type domBubbleMedia struct {
	Links []string `json:"links"`
	HTML  string   `json:"html"`
}

type domFillResult struct {
	OK  bool   `json:"ok"`
	Len int    `json:"len"`
	Err string `json:"err"`
}

type domFetchResult struct {
	OK   bool   `json:"ok"`
	MIME string `json:"mime"`
	B64  string `json:"b64"`
	Err  string `json:"err"`
}

const domPageStateExpr = `(() => {
  const body = document.body ? document.body.innerText : '';
  const hydration = document.querySelector('[data-hatch-shell-hydration-state]');
  return {
    ready: document.readyState === 'complete' && !!document.querySelector('textarea')
           && (!hydration || hydration.getAttribute('data-hatch-shell-hydration-state') === 'hydrated')
           && !body.includes('Connecting...'),
    hasInput: !!document.querySelector('textarea'),
    path: location.pathname,
    head: body.slice(0, 800),
  };
})()`

const domChatStateExpr = `(() => {
  const scrollers = [...document.querySelectorAll('*')].filter(e => {
    const s = getComputedStyle(e);
    return (s.overflowY === 'auto' || s.overflowY === 'scroll') && e.scrollHeight > e.clientHeight + 50;
  });
  scrollers.forEach(e => { e.scrollTop = e.scrollHeight; });
  const bubbles = [...document.querySelectorAll('div[class*="hatch-agent-bubble-bg"]')];
  const last = bubbles.length ? (bubbles[bubbles.length - 1].innerText || '').trim() : '';
  const atts = [...document.querySelectorAll('[data-testid^="hatch-chat-attachment-presentation-"]')].map(a => {
    const v = a.querySelector('video'), i = a.querySelector('img');
    const m = v || i;
    return {
      tid: a.getAttribute('data-testid') || '',
      kind: v ? 'video' : (i ? 'image' : 'unknown'),
      src: m ? (m.currentSrc || m.src || '') : '',
      w: m ? (m.videoWidth || m.naturalWidth || 0) : 0,
      h: m ? (m.videoHeight || m.naturalHeight || 0) : 0,
    };
  });
  const tail = document.body ? document.body.innerText.slice(-600) : '';
  return {
    agentCount: bubbles.length,
    lastText: last,
    generating: !!document.querySelector('button[aria-label*="Stop" i]'),
    approval: !!document.querySelector('[data-testid="hatch-inline-approval-card"]'),
    attachments: atts,
    tail
  };
})()`

const domDenyApprovalsExpr = `(() => {
  const denied = [];
  for (const card of document.querySelectorAll('[data-testid="hatch-inline-approval-card"]')) {
    const btn = [...card.querySelectorAll('button,[role=button]')]
      .find(b => /^(deny|decline|reject|don.t allow)$/i.test((b.innerText || '').trim()));
    if (btn && !btn.disabled) {
      btn.click();
      denied.push(card.getAttribute('aria-label') || 'approval request');
    }
  }
  return denied;
})()`

const domLastBubbleMediaExpr = `(() => {
  const bubbles = [...document.querySelectorAll('div[class*="hatch-agent-bubble-bg"]')];
  const b = bubbles.length ? bubbles[bubbles.length - 1] : null;
  if (!b) return { links: [], html: '' };
  const urls = [];
  const push = (u) => { if (u && !urls.includes(u)) urls.push(u); };
  b.querySelectorAll('video, source').forEach(m => push(m.currentSrc || m.src || ''));
  b.querySelectorAll('a[href]').forEach(a => push(a.href || ''));
  b.querySelectorAll('img').forEach(m => push(m.currentSrc || m.src || ''));
  const text = b.innerText || '';
  const re = /https?:\/\/[^\s)<>"']+/g;
  let mm; while ((mm = re.exec(text))) push(mm[0]);
  return { links: urls, html: (b.outerHTML || '').slice(0, 2000) };
})()`

const domClickSendExpr = `(() => {
  const btn = [...document.querySelectorAll('button,[role=button]')]
    .filter(b => b.offsetParent !== null)
    .find(b => /send|发送|發送|submit/i.test((b.getAttribute('aria-label') || '') + ' ' + (b.getAttribute('data-testid') || '')));
  if (!btn) return 'missing';
  if (btn.disabled) return 'disabled';
  btn.click();
  return 'clicked';
})()`

const domInputEmptyExpr = `!(document.querySelector('textarea') || {value: ''}).value`

func jsQuote(s string) string {
	raw, _ := json.Marshal(s)
	return string(raw)
}

func domFillInputExpr(text string) string {
	return fmt.Sprintf(`(() => {
  const ta = document.querySelector('textarea');
  if (!ta) return { ok: false, err: 'no-input' };
  ta.focus();
  const setter = Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, 'value').set;
  setter.call(ta, %s);
  ta.dispatchEvent(new Event('input', { bubbles: true }));
  return { ok: true, len: ta.value.length };
})()`, jsQuote(text))
}

func domAttachFileExpr(b64, mime, filename string) string {
	return fmt.Sprintf(`(() => {
  try {
    const input = document.querySelector('input[type="file"]');
    if (!input) return { ok: false, err: 'no-file-input' };
    const bin = atob(%s);
    const bytes = new Uint8Array(bin.length);
    for (let i = 0; i < bin.length; i++) bytes[i] = bin.charCodeAt(i);
    const dt = new DataTransfer();
    dt.items.add(new File([bytes], %s, { type: %s }));
    input.files = dt.files;
    input.dispatchEvent(new Event('change', { bubbles: true }));
    return { ok: true };
  } catch (e) { return { ok: false, err: String(e) }; }
})()`, jsQuote(b64), jsQuote(filename), jsQuote(mime))
}

func domFetchAsBase64Expr(targetURL string) string {
	return fmt.Sprintf(`(async () => {
  try {
    const r = await fetch(%s);
    const b = await r.blob();
    const buf = new Uint8Array(await b.arrayBuffer());
    let s = '';
    for (let i = 0; i < buf.length; i += 0x8000) s += String.fromCharCode.apply(null, buf.subarray(i, i + 0x8000));
    return { ok: true, mime: b.type || '', b64: btoa(s) };
  } catch (e) { return { ok: false, err: String(e) }; }
})()`, jsQuote(targetURL))
}
