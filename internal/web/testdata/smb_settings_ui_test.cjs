const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const { test } = require('node:test');
const vm = require('node:vm');

const assets = path.join(__dirname, '../assets');
const source = fs.readFileSync(path.join(assets, 'app.js'), 'utf8').replace(/\bboot\(\);\s*$/, '');
const html = fs.readFileSync(path.join(assets, 'index.html'), 'utf8');

function fixture(fail, confirm = false) {
  const ids = [...html.matchAll(/<(\w+)[^>]*?\bid="([^"]+)"[^>]*>/g)];
  const nodes = new Map(ids.map(([markup, tag, id]) => [id, {
    tagName: tag.toUpperCase(), type: /type="checkbox"/.test(markup) ? 'checkbox' : '',
    attributes: new Map(), classList: { toggle() {} },
    replaceChildren() {}, removeAttribute(key) { this.attributes.delete(key); },
    setAttribute(key, value) { this.attributes.set(key, value); },
    focus() { this.focused = true; },
  }]));
  const get = (id) => {
    assert.ok(nodes.has(id), 'missing ' + id);
    return nodes.get(id);
  };
  get('smb-advanced').contains = (control) => control === get('smb-extra');
  const initial = {
    settings: {
      listen_ip: '192.168.1.250', bind_device: 'br0', server_string: 'Keenetic', share_name: 'all',
      workgroup: 'WORKGROUP', ports: '445', min_protocol: 'SMB2', max_protocol: 'SMB3_11',
      enabled: true, guest_ok: false, share_readonly: false, force_user: true, extra_options: [],
      auto_disable_entware_samba: false,
    },
    share_path: '/opt/var/keenetic-smb-ui/share',
    locked: { ports: 'Time Machine', share_readonly: 'Folder ACL' },
    readonly: false,
  };
  const requests = [];
  const context = vm.createContext({
    initial, Option: class {}, document: { addEventListener() {}, getElementById: get },
    window: { confirm: () => confirm },
    loadLocalDisks() {},
    request: async (url, options) => {
      const patch = JSON.parse(options.body);
      requests.push([url, options.method, patch]);
      if (url === '/api/smb/conflicts/resolve') return { listeners: [], autostart: false };
      if (fail) throw Object.assign(new Error('invalid Samba setting'), { field: 'extra_options' });
      return { ...initial, settings: { ...initial.settings, ...patch } };
    },
  });
  vm.runInContext(source + '\n t = (value) => value; api = request; refresh = () => {}; renderSMBSettings(initial);', context);
  return {
    get, requests,
    renderConflicts: (conflict) => { context.conflict = conflict; vm.runInContext('renderSMBConflicts(conflict)', context); },
    resolve: () => vm.runInContext('resolveSMBConflict()', context),
    save: () => vm.runInContext('saveSMBSettings({ preventDefault() {} })', context),
  };
}

test('saving basic settings sends only editable changes', async () => {
  const ui = fixture(false);
  assert.equal(ui.get('smb-ports').disabled, true);
  assert.equal(ui.get('smb-sharero').disabled, true);
  assert.match(html, /id="smb-path" readonly/);
  assert.match(html, /<details id="smb-advanced">/);
  ui.get('smb-ports').value = '1445';
  ui.get('smb-name').value = 'Router';
  await ui.save();
  assert.deepEqual(ui.requests, [['/api/smb/settings', 'PATCH', { server_string: 'Router' }]]);
  assert.equal(ui.get('smb-name').value, 'Router');
});

test('a rejected advanced setting opens its panel and keeps the draft', async () => {
  const ui = fixture(true);
  const extra = ui.get('smb-extra');
  extra.value = 'unknown = yes';
  await ui.save();
  assert.equal(ui.get('smb-advanced').open, true);
  assert.equal(extra.value, 'unknown = yes');
  assert.equal(extra.attributes.get('aria-invalid'), 'true');
  assert.equal(extra.focused, true);
  assert.match(ui.get('smb-msg').textContent, /invalid Samba setting/);
});

test('advanced options are saved and loaded one per line', async () => {
  const ui = fixture(false);
  ui.get('smb-extra').value = 'kernel oplocks = yes\n\n  max log size = 500';
  await ui.save();
  assert.deepEqual(ui.requests[0][2], { extra_options: ['kernel oplocks = yes', 'max log size = 500'] });
  assert.equal(ui.get('smb-extra').value, 'kernel oplocks = yes\nmax log size = 500');
});

test('automatic standalone Samba resolution is saved on opt-in', async () => {
  const ui = fixture(false);
  const checkbox = ui.get('smb-auto-disable-entware');
  assert.equal(checkbox.checked, false);
  checkbox.checked = true;
  await ui.save();
  assert.deepEqual(ui.requests, [['/api/smb/settings', 'PATCH', { auto_disable_entware_samba: true }]]);
  assert.equal(checkbox.checked, true);
});

test('SMB conflicts are shown separately without resetting the settings draft', () => {
  const ui = fixture();
  ui.get('smb-ip').value = '192.168.1.251';
  ui.renderConflicts({
    listeners: [{ address: '0.0.0.0', port: 445, owner: 'Entware Samba' }],
    autostart: true, id: 'checked',
  });
  assert.match(ui.get('smb-conflict-status').textContent, /0\.0\.0\.0:445.*Entware Samba/);
  assert.match(ui.get('smb-conflict-status').textContent, /При запуске Entware/);
  assert.equal(ui.get('smb-ip').value, '192.168.1.251');
});

test('only explicit conflict confirmation sends the selected report ID', async () => {
  for (const confirm of [false, true]) {
    const ui = fixture(false, confirm);
    ui.renderConflicts({ autostart: true, id: 'checked' });
    await ui.resolve();
    assert.deepEqual(ui.requests, confirm ? [['/api/smb/conflicts/resolve', 'POST', { id: 'checked' }]] : []);
  }
});

test('extended logging waits for confirmation and restores the switch after a rejected change', async () => {
  const control = {};
  const message = {};
  const logs = {};
  let readonly = false;
  let resolveChange;
  let rejectChange;
  const context = vm.createContext({
    document: {
      addEventListener() {},
      getElementById: (id) => ({ 'logs-debug': control, 'logs-debug-msg': message, logs })[id],
    },
    request: async (url, options) => {
      if (url === '/api/logs') return 'samba.log';
      assert.equal(url, '/api/logs/debug');
      if (!options) return { enabled: false, readonly };
      assert.equal(options.method, 'PATCH');
      assert.deepEqual(JSON.parse(options.body), { enabled: control.checked });
      return new Promise((resolve, reject) => {
        resolveChange = resolve;
        rejectChange = reject;
      });
    },
  });
  vm.runInContext(source + '\napi = request;', context);
  const update = (enabled) => vm.runInContext(`updateLogDebug(${enabled})`, context);
  await update();
  assert.equal(control.checked, false);
  assert.equal(control.disabled, false);
  control.checked = true;
  const enable = update(true);
  assert.equal(control.disabled, true);
  resolveChange({ enabled: true, readonly: false });
  await enable;
  assert.equal(control.checked, true);
  await new Promise(setImmediate);
  assert.equal(logs.textContent, 'samba.log');

  control.checked = false;
  const disable = update(false);
  rejectChange(new Error('SMB session still active'));
  await disable;
  assert.equal(control.checked, true);
  assert.equal(control.disabled, false);
  assert.match(message.textContent, /SMB session still active/);

  readonly = true;
  await update();
  assert.equal(control.disabled, true);
});
