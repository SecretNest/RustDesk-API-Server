'use strict';

// The address book view. It talks to the same endpoints as the RustDesk client, so the
// page and the client always work on one address book. Loaded after app.js.

const book = {
  guid: '',
  peers: [],
  tags: [],            // [{name, color}] where color is the client's ARGB integer
  selected: new Set(), // tag names used as a filter
  query: '',
};

// The client stores a tag color as an ARGB integer; a color input wants #rrggbb.
function colorToHex(color) {
  return '#' + ((Number(color) >>> 0) & 0xffffff).toString(16).padStart(6, '0');
}

function hexToColor(hex) {
  return (0xff000000 | parseInt(hex.slice(1), 16)) >>> 0;
}

// A starting color for a new tag, picked by name so that tags differ without asking.
const tagPalette = ['#0f766e', '#b45309', '#1d4ed8', '#a21caf', '#4d7c0f', '#be123c', '#475569', '#7c3aed'];
function suggestedColor(name) {
  let sum = 0;
  for (const ch of name) sum += ch.codePointAt(0);
  return tagPalette[sum % tagPalette.length];
}

function tagColor(name) {
  const tag = book.tags.find((t) => t.name === name);
  return tag ? colorToHex(tag.color) : '#888888';
}

function dot(name) {
  const mark = el('span', { class: 'dot' });
  mark.style.backgroundColor = tagColor(name);
  return mark;
}

async function loadBook() {
  book.guid = (await api('POST', '/api/ab/personal')).guid;
  book.tags = await api('POST', '/api/ab/tags/' + book.guid);
  const peers = [];
  const pageSize = 100;
  for (let current = 1; ; current++) {
    const page = await api('POST', '/api/ab/peers?current=' + current + '&pageSize=' + pageSize + '&ab=' + encodeURIComponent(book.guid));
    peers.push(...page.data);
    if (page.data.length === 0 || peers.length >= page.total) break;
  }
  book.peers = peers;
  for (const name of book.selected) {
    if (!book.tags.some((t) => t.name === name)) book.selected.delete(name);
  }
  renderBook();
}
views.book.load = loadBook;

function peerTags(p) {
  return Array.isArray(p.tags) ? p.tags.filter((t) => typeof t === 'string') : [];
}

function matches(p) {
  if (book.selected.size > 0 && !peerTags(p).some((t) => book.selected.has(t))) return false;
  const q = book.query.trim().toLowerCase();
  if (!q) return true;
  const haystack = [p.id, p.alias, p.hostname, p.username, p.note, p.platform].filter((v) => typeof v === 'string').join('\n').toLowerCase();
  // Typing an ID with or without the spaces it is shown with finds it either way.
  return haystack.includes(q) || String(p.id).toLowerCase().includes(q.replace(/\s+/g, ''));
}

function renderTags() {
  const chips = book.tags.map((t) => {
    const chip = el('button', {
      type: 'button', class: 'chip', 'aria-pressed': book.selected.has(t.name) ? 'true' : 'false',
      title: 'Show only devices tagged ' + t.name,
      onclick: () => {
        if (!book.selected.delete(t.name)) book.selected.add(t.name);
        renderBook();
      },
    }, dot(t.name), el('span', { text: t.name }));
    const edit = el('button', { type: 'button', class: 'chip-edit', text: 'Edit', 'aria-label': 'Edit tag ' + t.name, onclick: () => openTagDialog(t) });
    return el('span', { class: 'tag' }, chip, edit);
  });
  $('book-tags').replaceChildren(...chips);
}

function peerRow(p) {
  const name = p.alias || p.hostname || '';
  const origin = [p.username, p.hostname].filter(Boolean).join('@');
  const nameCell = el('td', { class: 'wrap' }, el('span', { text: name }));
  if (origin && origin !== name) nameCell.append(el('span', { class: 'sub', text: origin }));
  const tagCell = el('td', { class: 'wrap' },
    el('span', { class: 'chips' }, ...peerTags(p).map((t) => el('span', { class: 'chip' }, dot(t), el('span', { text: t })))));
  return el('tr', null,
    idCell(String(p.id)),
    nameCell,
    cell(typeof p.platform === 'string' ? p.platform : ''),
    tagCell,
    cell(typeof p.note === 'string' ? p.note : '', 'wrap'),
    actions(
      button('Edit', () => openPeerDialog(p)),
      button('Delete', async () => {
        const go = await confirmAction('Delete from the address book?',
          formatId(String(p.id)) + (name ? ' (' + name + ')' : '') + ' is removed from your address book. The device itself is not affected.', 'Delete entry', true);
        if (go) run(() => api('DELETE', '/api/ab/peer/' + book.guid, [p.id]), 'Entry deleted.');
      }, 'danger'),
    ),
  );
}

function renderBook() {
  renderTags();
  const shown = book.peers.filter(matches);
  $('book-peers').replaceChildren(...shown.map(peerRow));
  $('book-table').hidden = shown.length === 0;
  const empty = $('book-empty');
  empty.hidden = shown.length !== 0;
  if (book.peers.length === 0) {
    empty.textContent = 'Your address book is empty. Add a device by its RustDesk ID here, or add one in the RustDesk client.';
  } else {
    empty.textContent = 'No entry matches the search or the selected tags.';
  }
  const total = book.peers.length;
  $('book-count').textContent = total === 0 ? '' : (shown.length === total ? total + (total === 1 ? ' entry' : ' entries') : shown.length + ' of ' + total + ' entries');
}

$('book-search').addEventListener('input', (event) => {
  book.query = event.target.value;
  renderBook();
});

// ---------- add or edit an entry ----------

// openPeerDialog adds an entry (peer === null) or edits an existing one.
function openPeerDialog(peer) {
  const adding = peer === null;
  $('peer-form').reset();
  $('peer-title').textContent = adding ? 'Add a device' : 'Edit ' + formatId(String(peer.id));
  $('peer-save').textContent = adding ? 'Add device' : 'Save changes';
  $('peer-id').value = adding ? '' : peer.id;
  $('peer-id').readOnly = !adding;
  $('peer-alias').value = adding ? '' : (peer.alias || '');
  $('peer-note').value = adding ? '' : (typeof peer.note === 'string' ? peer.note : '');
  const current = new Set(adding ? book.selected : peerTags(peer));
  const boxes = book.tags.map((t) => {
    const box = el('input', { type: 'checkbox', value: t.name });
    box.checked = current.has(t.name);
    return el('label', null, box, dot(t.name), el('span', { text: t.name }));
  });
  $('peer-tags').replaceChildren(...boxes);
  $('peer-tags-field').hidden = book.tags.length === 0;
  setMessage($('peer-error'), '', false);

  $('peer-form').onsubmit = async (event) => {
    event.preventDefault();
    // An ID is shown in groups of three; accept it typed that way.
    const id = adding ? $('peer-id').value.replace(/\s+/g, '') : peer.id;
    const entry = {
      id,
      alias: $('peer-alias').value.trim(),
      note: $('peer-note').value,
      tags: Array.from($('peer-tags').querySelectorAll('input:checked'), (box) => box.value),
    };
    try {
      if (!id) throw new Error('Enter the RustDesk ID of the device.');
      if (adding) {
        if (book.peers.some((p) => String(p.id) === id)) throw new Error(formatId(id) + ' is already in your address book.');
        await api('POST', '/api/ab/peer/add/' + book.guid, entry);
      } else {
        await api('PUT', '/api/ab/peer/update/' + book.guid, entry);
      }
      $('peer-dialog').close();
      show(adding ? 'Device added.' : 'Changes saved.', false);
      await loadBook();
    } catch (e) {
      setMessage($('peer-error'), e.message, true);
    }
  };
  $('peer-dialog').showModal();
}

$('book-add').addEventListener('click', () => openPeerDialog(null));

// ---------- add or edit a tag ----------

// openTagDialog adds a tag (tag === null) or renames, recolors, or deletes one.
function openTagDialog(tag) {
  const adding = tag === null;
  $('tag-form').reset();
  $('tag-title').textContent = adding ? 'Add a tag' : 'Edit tag ' + tag.name;
  $('tag-save').textContent = adding ? 'Add tag' : 'Save changes';
  $('tag-name').value = adding ? '' : tag.name;
  $('tag-color').value = adding ? tagPalette[book.tags.length % tagPalette.length] : colorToHex(tag.color);
  $('tag-delete').hidden = adding;
  let colorTouched = !adding;
  $('tag-color').oninput = () => { colorTouched = true; };
  $('tag-name').oninput = () => {
    if (!colorTouched) $('tag-color').value = suggestedColor($('tag-name').value);
  };
  setMessage($('tag-error'), '', false);

  $('tag-form').onsubmit = async (event) => {
    event.preventDefault();
    const name = $('tag-name').value.trim();
    const color = hexToColor($('tag-color').value);
    try {
      if (!name) throw new Error('Enter a name for the tag.');
      const taken = book.tags.some((t) => t.name === name) && (adding || name !== tag.name);
      if (taken) throw new Error('There is already a tag named ' + name + '.');
      if (adding) {
        await api('POST', '/api/ab/tag/add/' + book.guid, { name, color });
      } else {
        if (name !== tag.name) await api('PUT', '/api/ab/tag/rename/' + book.guid, { old: tag.name, new: name });
        if (color !== (Number(tag.color) >>> 0)) await api('PUT', '/api/ab/tag/update/' + book.guid, { name, color });
        if (book.selected.delete(tag.name)) book.selected.add(name);
      }
      $('tag-dialog').close();
      show(adding ? 'Tag added.' : 'Changes saved.', false);
      await loadBook();
    } catch (e) {
      setMessage($('tag-error'), e.message, true);
    }
  };

  $('tag-delete').onclick = async () => {
    $('tag-dialog').close();
    const go = await confirmAction('Delete this tag?',
      'The tag ' + tag.name + ' is deleted and taken off every entry that has it. The entries stay.', 'Delete tag', true);
    if (go) run(() => api('DELETE', '/api/ab/tag/' + book.guid, [tag.name]), 'Tag deleted.');
  };
  $('tag-dialog').showModal();
}

$('tag-add').addEventListener('click', () => openTagDialog(null));
