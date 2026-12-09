'use strict';

// Every value that comes from the server is rendered with textContent. Device details
// are reported by unauthenticated clients and must never be interpreted as markup.

const $ = (id) => document.getElementById(id);
let token = sessionStorage.getItem('token') || '';
let me = null;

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

function show(text, isError) {
  const box = $('message');
  box.textContent = text;
  box.className = isError ? 'error' : '';
  box.hidden = !text;
}

function cell(text, className) {
  const td = document.createElement('td');
  td.textContent = text;
  if (className) td.className = className;
  return td;
}

function button(label, onClick, className) {
  const b = document.createElement('button');
  b.type = 'button';
  b.textContent = label;
  if (className) b.className = className;
  b.addEventListener('click', onClick);
  return b;
}

function actions(...buttons) {
  const td = document.createElement('td');
  td.append(...buttons);
  return td;
}

function when(seconds) {
  return seconds ? new Date(seconds * 1000).toLocaleString() : '';
}

// run performs an action, reports the result, and reloads the tables.
async function run(action, done) {
  try {
    await action();
    show(done, false);
    await load();
  } catch (e) {
    show(e.message, true);
  }
}

function userRow(u) {
  const tr = document.createElement('tr');
  const self = u.name === me.name;
  const buttons = [
    button('Set password', () => {
      const password = prompt('New password for ' + u.name + ' (at least 8 characters):');
      if (password) run(() => api('PUT', '/api/admin/users/' + u.id + '/password', { password }), 'Password changed.');
    }),
  ];
  if (!self) {
    const next = u.status === 1 ? 0 : 1;
    buttons.push(button(next === 1 ? 'Enable' : 'Disable', () =>
      run(() => api('PUT', '/api/admin/users/' + u.id + '/status', { status: next }), next === 1 ? 'User enabled.' : 'User disabled.')));
    buttons.push(button('Delete', () => {
      if (confirm('Delete user ' + u.name + ' and their address book?')) {
        run(() => api('DELETE', '/api/admin/users/' + u.id), 'User deleted.');
      }
    }, 'danger'));
  }
  tr.append(
    cell(u.name),
    cell(u.is_admin ? 'Administrator' : 'User'),
    cell(u.status === 1 ? 'Active' : 'Disabled'),
    cell(when(u.created_at)),
    actions(...buttons),
  );
  return tr;
}

function deviceRow(d) {
  const tr = document.createElement('tr');
  const buttons = [];
  if (d.user) {
    buttons.push(button('Unbind', () =>
      run(() => api('POST', '/api/admin/devices/' + encodeURIComponent(d.id) + '/unbind'), 'Device unbound.')));
  }
  buttons.push(button('Delete', () => {
    if (confirm('Delete device ' + d.id + '?')) {
      run(() => api('DELETE', '/api/admin/devices/' + encodeURIComponent(d.id)), 'Device deleted.');
    }
  }, 'danger'));
  tr.append(
    cell(d.id),
    cell(d.hostname, 'wrap'),
    cell(d.username, 'wrap'),
    cell(d.os, 'wrap'),
    cell(d.version),
    cell(d.user || '(none)'),
    cell(when(d.last_online_at)),
    cell(d.refused_user ? 'Login by ' + d.refused_user + ' was refused on ' + when(d.refused_at) + ': the ID belongs to another account. Unbind the device to let it be claimed.' : '', 'wrap'),
    actions(...buttons),
  );
  return tr;
}

function myDeviceRow(d) {
  const tr = document.createElement('tr');
  tr.append(
    cell(d.id),
    cell(d.hostname, 'wrap'),
    cell(d.username, 'wrap'),
    cell(d.os, 'wrap'),
    cell(d.version),
    cell(when(d.last_online_at)),
    actions(button('Remove', () => {
      if (confirm('Remove device ' + d.id + ' from your account? It is added again the next time you log in on it.')) {
        run(() => api('POST', '/api/self/devices/' + encodeURIComponent(d.id) + '/unbind'), 'Device removed from your account.');
      }
    })),
  );
  return tr;
}

async function load() {
  const mine = await api('GET', '/api/self/devices');
  $('my-devices').replaceChildren(...mine.map(myDeviceRow));
  $('my-devices-table').hidden = mine.length === 0;
  $('my-devices-empty').hidden = mine.length !== 0;
  if (!me.is_admin) return;
  const [users, devices] = await Promise.all([api('GET', '/api/admin/users'), api('GET', '/api/admin/devices')]);
  $('users').replaceChildren(...users.map(userRow));
  $('devices').replaceChildren(...devices.map(deviceRow));
}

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
  $('users-section').hidden = !me.is_admin;
  $('devices-section').hidden = !me.is_admin;
  try {
    await load();
  } catch (e) {
    show(e.message, true);
  }
}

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
    show('', false);
    await render();
  } catch (e) {
    show(e.message, true);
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

$('create-user').addEventListener('submit', (event) => {
  event.preventDefault();
  const form = event.target;
  run(async () => {
    await api('POST', '/api/admin/users', {
      name: $('new-name').value,
      password: $('new-password').value,
      is_admin: $('new-admin').checked,
    });
    form.reset();
  }, 'User added.');
});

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
    show('Password changed. Log in again with the new password.', false);
  } catch (e) {
    show(e.message, true);
  }
});

render();
