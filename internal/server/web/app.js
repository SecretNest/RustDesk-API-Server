'use strict';

// Every value that comes from the server is rendered with textContent. Device details
// are reported by unauthenticated clients and must never be interpreted as markup.

const $ = (id) => document.getElementById(id);
let token = sessionStorage.getItem('token') || '';
let me = null;

// ---------- small helpers ----------

// el builds an element. attrs: class, text, on<event> handlers, or plain attributes.
function el(tag, attrs, ...children) {
  const node = document.createElement(tag);
  for (const [key, value] of Object.entries(attrs || {})) {
    if (value === null || value === undefined || value === false) continue;
    if (key === 'class') node.className = value;
    else if (key === 'text') node.textContent = value;
    else if (key.startsWith('on')) node.addEventListener(key.slice(2), value);
    else node.setAttribute(key, value === true ? '' : value);
  }
  node.append(...children.filter((child) => child !== null && child !== undefined));
  return node;
}

function cell(text, className) {
  return el('td', { class: className, text: text || '' });
}

function button(label, onClick, className) {
  return el('button', { type: 'button', class: className, text: label, onclick: onClick });
}

function actions(...buttons) {
  return el('td', { class: 'actions' }, ...buttons);
}

function when(seconds) {
  return seconds ? new Date(seconds * 1000).toLocaleString() : '';
}

// formatId sets a numeric RustDesk ID in groups of three, the way the client shows it.
function formatId(id) {
  return /^\d{7,}$/.test(id) ? id.replace(/\B(?=(\d{3})+$)/g, ' ') : id;
}

function idCell(id) {
  return el('td', { class: 'rid', text: formatId(id) });
}

function setMessage(box, text, isError) {
  box.textContent = text || '';
  box.classList.toggle('error', Boolean(isError));
  box.hidden = !text;
}

function show(text, isError) {
  setMessage($('message'), text, isError);
}

async function api(method, path, body) {
  const headers = {};
  if (token) headers.Authorization = 'Bearer ' + token;
  const init = { method, headers };
  if (body !== undefined) {
    headers['Content-Type'] = 'application/json';
    init.body = JSON.stringify(body);
  }
  const resp = await fetch(path, init);
  const text = await resp.text();
  let data = null;
  if (text) {
    try {
      data = JSON.parse(text);
    } catch (e) {
      throw new Error('HTTP ' + resp.status);
    }
  }
  if (resp.status === 401 && path !== '/api/login') {
    setToken('');
    render();
  }
  if (data && data.error) throw new Error(data.error);
  if (!resp.ok) throw new Error('HTTP ' + resp.status);
  return data;
}

function setToken(value) {
  token = value;
  if (value) {
    sessionStorage.setItem('token', value);
  } else {
    sessionStorage.removeItem('token');
    me = null;
  }
}

// run performs an action, reports the result, and reloads the current view.
async function run(action, done) {
  try {
    await action();
    show(done, false);
    await loadView(currentView);
  } catch (e) {
    show(e.message, true);
  }
}

// confirmAction asks in a dialog and resolves to true when the user goes ahead.
function confirmAction(title, text, okLabel, danger) {
  const dialog = $('confirm-dialog');
  $('confirm-title').textContent = title;
  $('confirm-text').textContent = text;
  $('confirm-ok').textContent = okLabel;
  $('confirm-ok').className = danger ? 'danger' : 'primary';
  return new Promise((resolve) => {
    dialog.addEventListener('close', () => resolve(dialog.returnValue === 'ok'), { once: true });
    dialog.returnValue = 'cancel';
    dialog.showModal();
  });
}

for (const closer of document.querySelectorAll('[data-close]')) {
  closer.addEventListener('click', () => closer.closest('dialog').close());
}

// ---------- views ----------

// Each view loads its own data when shown. book.js fills in views.book.load.
const views = {
  book: { load: async () => {} },
  devices: { load: loadMyDevices },
  account: { load: async () => {} },
  users: { load: loadUsers, admin: true },
  'all-devices': { load: loadAllDevices, admin: true },
};
let currentView = 'book';

function viewFromHash() {
  const name = location.hash.slice(1);
  const view = views[name];
  if (!view || (view.admin && !(me && me.is_admin))) return 'book';
  return name;
}

async function loadView(name) {
  try {
    await views[name].load();
  } catch (e) {
    show(e.message, true);
  }
}

async function showView(name) {
  currentView = name;
  for (const section of document.querySelectorAll('.view')) {
    section.hidden = section.id !== 'view-' + name;
  }
  for (const link of document.querySelectorAll('#nav a')) {
    if (link.dataset.view === name) link.setAttribute('aria-current', 'page');
    else link.removeAttribute('aria-current');
  }
  await loadView(name);
}

window.addEventListener('hashchange', () => {
  if (!me) return;
  show('', false);
  showView(viewFromHash());
});

async function render() {
  if (token && !me) {
    try {
      me = await api('POST', '/api/currentUser', {});
    } catch (e) {
      setToken('');
    }
  }
  const loggedIn = Boolean(token && me);
  $('login-view').hidden = loggedIn;
  $('app-view').hidden = !loggedIn;
  $('session').hidden = !loggedIn;
  if (!loggedIn) return;
  $('whoami').textContent = me.name;
  $('nav-admin').hidden = !me.is_admin;
  await showView(viewFromHash());
}

// ---------- session ----------

$('login-view').addEventListener('submit', async (event) => {
  event.preventDefault();
  try {
    const result = await api('POST', '/api/login', {
      username: $('login-name').value,
      password: $('login-password').value,
      type: 'account',
    });
    setToken(result.access_token);
    me = result.user;
    $('login-password').value = '';
    setMessage($('login-message'), '', false);
    show('', false);
    await render();
  } catch (e) {
    setMessage($('login-message'), e.message, true);
  }
});

$('logout').addEventListener('click', async () => {
  try {
    await api('POST', '/api/logout', {});
  } catch (e) {
    // The session is discarded locally either way.
  }
  setToken('');
  show('', false);
  render();
});

// ---------- my devices ----------

function myDeviceRow(d) {
  return el('tr', null,
    idCell(d.id),
    cell(d.hostname, 'wrap'),
    cell(d.username, 'wrap'),
    cell(d.os, 'wrap'),
    cell(d.version),
    cell(when(d.last_online_at)),
    actions(button('Remove', async () => {
      const go = await confirmAction('Remove this device?',
        'Device ' + formatId(d.id) + ' leaves your account. It is added again the next time you log in on it.', 'Remove device', true);
      if (go) run(() => api('POST', '/api/self/devices/' + encodeURIComponent(d.id) + '/unbind'), 'Device removed.');
    })),
  );
}

async function loadMyDevices() {
  const mine = await api('GET', '/api/self/devices');
  $('my-devices').replaceChildren(...mine.map(myDeviceRow));
  $('my-devices-table').hidden = mine.length === 0;
  $('my-devices-empty').hidden = mine.length !== 0;
}

// ---------- account ----------

$('self-password').addEventListener('submit', async (event) => {
  event.preventDefault();
  try {
    await api('PUT', '/api/self/password', {
      old_password: $('old-password').value,
      new_password: $('new-self-password').value,
    });
    event.target.reset();
    setToken('');
    await render();
    setMessage($('login-message'), 'Password changed. Log in again with the new password.', false);
  } catch (e) {
    show(e.message, true);
  }
});

// ---------- administration: users ----------

// openUserDialog adds a user (user === null) or sets the password of an existing one.
function openUserDialog(user) {
  const adding = user === null;
  $('user-form').reset();
  $('user-title').textContent = adding ? 'Add user' : 'Set password for ' + user.name;
  $('user-save').textContent = adding ? 'Add user' : 'Set password';
  $('user-name-field').hidden = !adding;
  $('user-name').required = adding;
  $('user-admin-field').hidden = !adding;
  setMessage($('user-error'), '', false);
  $('user-form').onsubmit = async (event) => {
    event.preventDefault();
    try {
      if (adding) {
        await api('POST', '/api/admin/users', {
          name: $('user-name').value,
          password: $('user-password').value,
          is_admin: $('user-admin').checked,
        });
      } else {
        await api('PUT', '/api/admin/users/' + user.id + '/password', { password: $('user-password').value });
      }
      $('user-dialog').close();
      show(adding ? 'User added.' : 'Password set.', false);
      await loadView(currentView);
    } catch (e) {
      setMessage($('user-error'), e.message, true);
    }
  };
  $('user-dialog').showModal();
}

$('user-add').addEventListener('click', () => openUserDialog(null));

function userRow(u) {
  const self = u.name === me.name;
  const buttons = [button('Set password', () => openUserDialog(u))];
  if (!self) {
    const next = u.status === 1 ? 0 : 1;
    buttons.push(button(next === 1 ? 'Enable' : 'Disable', () =>
      run(() => api('PUT', '/api/admin/users/' + u.id + '/status', { status: next }), next === 1 ? 'User enabled.' : 'User disabled.')));
    buttons.push(button('Delete', async () => {
      const go = await confirmAction('Delete this user?',
        'User ' + u.name + ' and their address book are deleted. Their devices stay, without an account.', 'Delete user', true);
      if (go) run(() => api('DELETE', '/api/admin/users/' + u.id), 'User deleted.');
    }, 'danger'));
  }
  return el('tr', null,
    cell(u.name + (self ? ' (you)' : '')),
    cell(u.is_admin ? 'Administrator' : 'User'),
    cell(u.status === 1 ? 'Active' : 'Disabled'),
    cell(when(u.created_at)),
    actions(...buttons),
  );
}

async function loadUsers() {
  const users = await api('GET', '/api/admin/users');
  $('users').replaceChildren(...users.map(userRow));
}

// ---------- administration: all devices ----------

function deviceRow(d) {
  const buttons = [];
  if (d.user) {
    buttons.push(button('Unbind', async () => {
      const go = await confirmAction('Unbind this device?',
        'Device ' + formatId(d.id) + ' leaves the account ' + d.user + '. The next login on it claims it.', 'Unbind device', false);
      if (go) run(() => api('POST', '/api/admin/devices/' + encodeURIComponent(d.id) + '/unbind'), 'Device unbound.');
    }));
  }
  buttons.push(button('Delete', async () => {
    const go = await confirmAction('Delete this device?',
      'The record of device ' + formatId(d.id) + ' is deleted. A device that is still running registers again.', 'Delete device', true);
    if (go) run(() => api('DELETE', '/api/admin/devices/' + encodeURIComponent(d.id)), 'Device deleted.');
  }, 'danger'));
  const notice = d.refused_user
    ? 'Login by ' + d.refused_user + ' was refused on ' + when(d.refused_at) + ': the ID belongs to another account. Unbind the device to let it be claimed.'
    : '';
  return el('tr', null,
    idCell(d.id),
    cell(d.hostname, 'wrap'),
    cell(d.username, 'wrap'),
    cell(d.os, 'wrap'),
    cell(d.version),
    cell(d.user || 'None'),
    cell(when(d.last_online_at)),
    cell(notice, 'wrap notice'),
    actions(...buttons),
  );
}

async function loadAllDevices() {
  const devices = await api('GET', '/api/admin/devices');
  $('devices').replaceChildren(...devices.map(deviceRow));
  $('devices-table').hidden = devices.length === 0;
  $('devices-empty').hidden = devices.length !== 0;
}

// Both scripts have run by the time this fires, so every view has its loader.
document.addEventListener('DOMContentLoaded', render);
