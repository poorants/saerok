// The pages work without this; it adds copying, dialogs, preview and shortcuts.
const $ = (q, el = document) => el.querySelector(q);

addEventListener('click', async e => {
  const b = e.target.closest('button');
  const menu = $('.menu[open]');
  if (menu && (!menu.contains(e.target) || b)) menu.open = false;
  if (e.target instanceof HTMLDialogElement) e.target.close();
  if (!b) return;
  if (b.dataset.dialog) $('#' + b.dataset.dialog).showModal();
  if ('close' in b.dataset) b.closest('dialog').close();
  if ('reveal' in b.dataset) {
    b.previousElementSibling.querySelectorAll('[hidden]').forEach(x => x.hidden = false);
    b.remove();
  }
  if (b.dataset.copy) {
    await copy(b.dataset.copy);
    const was = b.textContent;
    b.textContent = 'Copied';
    setTimeout(() => b.textContent = was, 1200);
  }
});

// The clipboard API needs HTTPS, which a Tailscale address does not have.
async function copy(text) {
  if (navigator.clipboard) return navigator.clipboard.writeText(text);
  const t = Object.assign(document.createElement('textarea'), { value: text, className: 'sr' });
  document.body.append(t);
  t.select();
  document.execCommand('copy');
  t.remove();
}

addEventListener('keydown', e => {
  if (e.key === '/' && !e.target.closest('input, textarea, select')) {
    const q = $('input[type=search]');
    if (q) { e.preventDefault(); q.focus(); q.select(); }
  }
  if (e.key === 's' && (e.ctrlKey || e.metaKey) && $('.editor')) {
    e.preventDefault();
    $('.editor').requestSubmit();
  }
});

document.querySelectorAll('[data-auto] select').forEach(s => s.onchange = () => s.form.requestSubmit());

document.querySelectorAll('time').forEach(t => t.title = new Date(t.dateTime).toLocaleString());

const editor = $('.editor');
if (editor) {
  const text = $('textarea', editor), shown = $('.preview', editor), write = $('[data-write]'), preview = $('[data-preview]');
  const show = on => {
    shown.hidden = !on;
    text.hidden = on;
    preview.setAttribute('aria-pressed', on);
    write.setAttribute('aria-pressed', !on);
  };
  write.onclick = () => { show(false); text.focus(); };
  preview.onclick = async () => {
    const r = await fetch('/preview', { method: 'POST', body: new URLSearchParams({ path: editor.path.value, body: text.value }) });
    shown.innerHTML = r.ok ? await r.text() : 'The preview did not load.';
    show(true);
  };
  editor.addEventListener('invalid', () => show(false), true);
  let changed = !!$('.note', editor);
  editor.addEventListener('input', () => changed = true);
  editor.addEventListener('submit', () => changed = false);
  addEventListener('beforeunload', e => { if (changed) e.preventDefault(); });
}
