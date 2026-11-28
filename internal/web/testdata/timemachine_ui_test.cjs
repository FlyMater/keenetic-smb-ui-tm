const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const { test } = require('node:test');
const vm = require('node:vm');

const assets = path.join(__dirname, '../assets');
const script = fs.readFileSync(path.join(assets, 'timemachine.js'), 'utf8');
const html = fs.readFileSync(path.join(assets, 'index.html'), 'utf8');
const ids = new Set([...html.matchAll(/\bid="([^"]+)"/g)].map((match) => match[1]));

class Element {
  children = [];
  listeners = {};
  dataset = {};
  attributes = {};
  classes = new Set();
  classList = {
    toggle: (name, force) => force ? this.classes.add(name) : this.classes.delete(name),
    add: (name) => this.classes.add(name),
    remove: (name) => this.classes.delete(name),
    contains: (name) => this.classes.has(name),
  };
  replaceChildren(...children) { this.children = children; }
  append(...children) { this.children.push(...children); }
  insertRow() { const row = new Element(); this.append(row); return row; }
  insertCell() { const cell = new Element(); this.append(cell); return cell; }
  addEventListener(name, handler) { this.listeners[name] = handler; }
  setAttribute(name, value) { this.attributes[name] = value; }
  querySelectorAll(selector) {
    assert.equal(selector, '[data-tm-disk]');
    return this.children.flatMap((child) =>
      Object.hasOwn(child.dataset, 'tmDisk') ? [child] : child.querySelectorAll(selector));
  }
  reportValidity() { return true; }
  focus() {}
  scrollIntoView() {}
}

function fixture({
  efi = false, empty = false, saved = false, disconnected = false, confirmation = false, partial = false,
  ungrouped = [], savedProfile, otherDisks = [], folderShares = {}, previewError, lostResponse = false,
  forgettable = [], readonly = false, forgetConflict = false,
} = {}) {
  const elements = new Map();
  const $ = (id) => {
    assert.ok(ids.has(id), 'missing page field ' + id);
    if (!elements.has(id)) elements.set(id, new Element());
    return elements.get(id);
  };
  const part = { name: 'sda2', id: 'part-id', uuid: 'data', label: 'Archive', size: 600, filesystem: 'hfsplus' };
  const disk = { name: 'sda', id: 'disk-id', size: 1200, partitions: empty ? [] : [part] };
  if (efi) disk.partitions.unshift({ name: 'sda1', id: 'efi-id', label: 'EFI', size: 200, filesystem: 'vfat' });
  const mounted = { uuid: 'data', device: 'sda2', mount_point: '/tmp/mnt/Archive', total: 600, free: 200, filesystem: 'ufsd' };
  const state = {
    share: 'all',
    readonly,
    forgettable_disks: forgettable,
    disks: [
      ...((saved || savedProfile) ? [{ uuid: 'data', publish: true, time_machine:
        savedProfile || { enabled: true, share: 'TimeMachine', user: 'backup' } }] : []),
      ...otherDisks,
    ],
    occupied_folder_shares: folderShares,
    volumes: [...(empty || disconnected ? [] : [mounted]), ...ungrouped],
    users: [{ name: 'backup' }],
    diagnostics: saved ? { data: { smb: 'running', disk: 'ready',
      publication_smb_url: 'smb://192.168.1.250/USB-Archive', smb_url: 'smb://192.168.1.250/TimeMachine' } } : {},
    format_inventory: { disks: [disk], formats: [{ name: 'ext4' }, { name: 'ntfs' }] },
  };
  const requests = [];
  const dialogs = [];
  let progress = {};
  const context = vm.createContext({
    $, state, Node: Element, document: { createElement: () => new Element() },
    AbortController, AbortSignal, setTimeout: () => 1, clearTimeout() {},
    t: (text) => text, fmtBytes: (amount) => String(amount),
    window: { confirm: (summary) => { dialogs.push(summary); return confirmation; } },
    api: async (endpoint, options) => {
      if (!options) return state;
      if (endpoint.endsWith('/format/status')) {
        if (progress instanceof Error) throw progress;
        return progress;
      }
      const data = JSON.parse(options.body);
      requests.push({ endpoint, data });
      if (endpoint.endsWith('/forget')) {
        if (forgetConflict) {
          state.volumes = [mounted];
          throw Object.assign(new Error('The saved USB volume is connected or still published'), { status: 409 });
        }
        state.disks = state.disks.filter((disk) => disk.uuid !== data.uuid);
        return { forgotten: true };
      }
      if (!endpoint.endsWith('/format')) return { status: 'applied' };
      if (!data.confirmation) {
        if (previewError) throw previewError;
        return { id: 1, confirmation: 'one-time', disk, format: data.format,
          devices: disk.partitions.filter((device) => !data.partition || data.partition === device.name),
          publications: ['all/local-Archive'] };
      }
      if (lostResponse) throw new Error('Network error');
      if (partial) {
        part.uuid = 'new-volume';
        state.volumes[0].uuid = part.uuid;
        return { status: 'formatted', stage: 'publishing', uuid: part.uuid, error: 'Samba not ready' };
      }
      return { status: 'applied' };
    },
  });
  vm.runInContext(script + '\n diskState = state; renderLocalDisks(); showBackupEditor();', context);
  const checkbox = (row) => {
    const control = $('local-disk-rows').children[row].children[4].children[0];
    return control.children[0] || control;
  };
  const select = (row) => {
    assert.equal(checkbox(row).disabled, false);
    checkbox(row).checked = true;
    checkbox(row).onchange();
    $('tm-user').value = 'backup';
  };
  const apply = () => $('disk-apply').onclick();
  const modes = () => $('tm-storage-mode').children.map((option) => option.value);
  const reconnect = () => {
    state.volumes = [mounted];
    return $('disk-refresh').onclick();
  };
  const report = (status) => {
    progress = status;
    return vm.runInContext('restoreDiskFormatStatus()', context);
  };
  return { $, requests, dialogs, checkbox, select, apply, modes, reconnect, report };
}

test('published SMB resources have distinct connection links', () => {
  const ui = fixture({ saved: true });
  const details = ui.$('local-disk-rows').children[1].children[5].children[0];
  assert.deepEqual(details.children.map(({ children: [link] }) => link.href), [
    'smb://192.168.1.250/USB-Archive', 'smb://192.168.1.250/TimeMachine',
  ]);
  const offline = fixture({ saved: true, disconnected: true });
  assert.equal(offline.$('local-disk-rows').children[3].children[5].children[0].children.length, 0);
});

test('configure opens and closes the same Time Machine form', () => {
  const ui = fixture({ saved: true });
  const [button] = ui.$('local-disk-rows').querySelectorAll('[data-tm-disk]');
  const row = ui.$('local-disk-rows').children[1];
  const controls = row.children[4].children[0];
  assert.deepEqual([row.children[3].children[0].type, controls.children[0].type], ['checkbox', 'checkbox']);
  assert.equal(controls.children[1], button);
  const form = ui.$('tm-form');
  assert.equal(form.classList.contains('hidden'), true);
  button.onclick();
  assert.equal(form.classList.contains('hidden'), false);
  assert.equal(button.attributes['aria-expanded'], 'true');
  button.onclick();
  assert.equal(form.classList.contains('hidden'), true);
  assert.equal(button.attributes['aria-expanded'], 'false');
});

test('USB rows show the detected filesystem for mounted, unmounted, and ungrouped volumes', () => {
  const ui = fixture({ efi: true, ungrouped: [
    { uuid: 'external', mount_point: '/tmp/mnt/external', filesystem: 'ntfs3' },
    { uuid: 'unknown', mount_point: '/tmp/mnt/unknown', filesystem: 'fuseblk' },
  ] });
  const filesystems = ui.$('local-disk-rows').children.map((row) => row.children[2].textContent);
  assert.deepEqual(filesystems, ['—', 'FAT', 'HFS+', 'NTFS', '—']);
});

test('selecting a data partition with an unmounted EFI neighbor defaults to keeping the data', async () => {
  const ui = fixture({ efi: true });
  assert.equal(ui.$('local-disk-rows').children.length, 3);
  assert.match(ui.$('local-disk-rows').children[1].children[0].children[0].textContent, /sda1.*EFI/);
  assert.equal(ui.$('local-disk-rows').children[2].children[0].children[0].children[0].textContent, '/tmp/mnt/Archive');
  ui.select(2);
  assert.deepEqual(ui.modes(), ['keep', 'format']);
  assert.equal(ui.$('tm-storage-mode').value, 'keep');
  await ui.apply();
  assert.equal(ui.requests.length, 1);
  assert.equal(ui.requests[0].endpoint, '/api/local-disks');
  assert.equal(ui.requests[0].data.disks[0].uuid, 'data');
  assert.equal(ui.requests[0].data.disks[0].whole_disk, undefined);
  assert.equal(ui.dialogs.length, 0);
});

test('whole disk selection counts EFI and only previews when erasure is cancelled', async () => {
  const ui = fixture({ efi: true });
  ui.select(0);
  assert.deepEqual(ui.modes(), ['format']);
  await ui.apply();
  assert.equal(ui.requests.length, 1);
  assert.equal(ui.requests[0].data.partition, undefined);
  assert.match(ui.dialogs[0], /sda1.*sda2/);
  assert.match(ui.dialogs[0], /all\/local-Archive/);
  assert.match(ui.dialogs[0], /GPT/);
  assert.match(ui.$('disk-format-message').textContent, /отменено/);
});

test('a protected disk shows the preflight refusal next to Apply and is not formatted', async () => {
  const reason = 'Cannot identify an active swap device';
  const ui = fixture({ empty: true, previewError: Object.assign(new Error(reason), { status: 422 }) });
  ui.$('disk-message').textContent = 'Сохранено.';
  ui.select(0);
  await ui.apply();
  assert.equal(ui.requests.length, 1);
  assert.equal(ui.dialogs.length, 0);
  assert.equal(ui.$('disk-message').textContent, '');
  assert.match(ui.$('disk-format-message').textContent, /Форматирование не началось/);
  assert.match(ui.$('disk-format-message').textContent, /Cannot identify an active swap device/);
  assert.equal(ui.$('disk-controls').inert, false);
});

test('refresh restores active progress and shows the final result', async () => {
  const ui = fixture();
  const running = { id: 1, disk: 'sda', status: 'running', stage: 'partitioning', started_at: Date.now() - 1000 };
  await ui.report(running);
  assert.equal(ui.$('disk-controls').inert, true);
  assert.match(ui.$('disk-format-message').textContent, /Размечаю диск/);
  await ui.report({ ...running, stage: 'formatting', writing: true });
  assert.match(ui.$('disk-format-message').textContent, /Форматирую диск/);
  await ui.apply();
  assert.equal(ui.requests.length, 0);
  await ui.report({ ...running, stage: 'complete', status: 'applied', finished_at: Date.now() });
  assert.equal(ui.$('disk-controls').inert, false);
  assert.match(ui.$('disk-format-message').textContent, /Ресурс Time Machine добавлен/);
});

test('polling recovers a lost response with no second erase request', async () => {
  const ui = fixture({ confirmation: true, lostResponse: true });
  ui.select(1);
  const mode = ui.$('tm-storage-mode');
  mode.value = 'format';
  mode.onchange();
  await ui.apply();
  assert.match(ui.$('disk-format-message').textContent, /Связь с роутером потеряна/);
  assert.equal(ui.$('disk-controls').inert, true);
  await ui.apply();
  await ui.report(new Error('offline'));
  assert.match(ui.$('disk-format-message').textContent, /Связь с роутером потеряна/);
  await ui.report({ id: 1, disk: 'sda', partition: 'sda2', status: 'formatted', stage: 'publishing',
    uuid: 'data', profile: { enabled: true, share: 'TimeMachine', user: 'backup' },
    error: 'Samba not ready', started_at: Date.now() - 5000, finished_at: Date.now() });
  assert.equal(ui.requests.length, 2);
  assert.equal(ui.$('disk-controls').inert, false);
  assert.match(ui.$('disk-format-message').textContent, /без форматирования/);
  ui.select(1);
  assert.deepEqual(ui.modes(), ['keep']);
});

test('keeping the only volume sends the physical disk identity', async () => {
  const ui = fixture();
  ui.select(0);
  assert.deepEqual(ui.modes(), ['keep', 'format']);
  await ui.apply();
  assert.deepEqual(ui.requests[0].data.disks[0].whole_disk, { name: 'sda', id: 'disk-id' });
});

test('an empty physical disk offers formatting only', () => {
  const ui = fixture({ empty: true });
  assert.equal(ui.$('local-disk-rows').children.length, 1);
  ui.select(0);
  assert.deepEqual(ui.modes(), ['format']);
  assert.equal(ui.$('tm-share').value, 'TimeMachine');
});

test('formatting suggests TimeMachine in place of a previously saved name and keeps manual edits', async () => {
  const ui = fixture({ savedProfile: { enabled: false, share: 'OldBackup', user: 'backup' } });
  ui.select(1);
  assert.equal(ui.$('tm-share').value, 'OldBackup');
  const mode = ui.$('tm-storage-mode');
  mode.value = 'format';
  mode.onchange();
  assert.equal(ui.$('tm-share').value, 'TimeMachine');
  ui.$('tm-share').value = 'MacBackup';
  ui.$('tm-form').listeners.input({ target: { id: 'tm-share' } });
  mode.value = 'keep';
  mode.onchange();
  assert.equal(ui.$('tm-share').value, 'OldBackup');
  mode.value = 'format';
  mode.onchange();
  assert.equal(ui.$('tm-share').value, 'MacBackup');
  await ui.apply();
  assert.equal(ui.requests[0].data.time_machine.share, 'MacBackup');
});

test('formatting suggests the first available TimeMachine name', () => {
  const ui = fixture({ empty: true,
    otherDisks: [{ uuid: 'other', time_machine: { enabled: true, share: 'timemachine' } }],
    folderShares: { archive: 'TimeMachine-2' },
  });
  ui.select(0);
  assert.equal(ui.$('tm-share').value, 'TimeMachine-3');
});

test('an unmounted partition can only be formatted within its own boundaries', async () => {
  const ui = fixture({ disconnected: true });
  ui.select(1);
  assert.deepEqual(ui.modes(), ['format']);
  await ui.apply();
  assert.equal(ui.requests[0].data.partition, 'sda2');
  assert.doesNotMatch(ui.dialogs[0], /GPT/);
});

test('a sole active resource is checked on both rows and a multi-partition disk protects active resources', async () => {
  const ui = fixture({ saved: true });
  assert.equal(ui.checkbox(0).checked, true);
  assert.equal(ui.checkbox(1).checked, true);
  ui.checkbox(0).checked = false;
  ui.checkbox(0).onchange();
  assert.equal(ui.checkbox(1).checked, false);
  await ui.apply();
  assert.equal(ui.requests[0].data.disks[0].time_machine.enabled, false);

  const multi = fixture({ saved: true, efi: true });
  assert.equal(multi.checkbox(0).disabled, true);
  assert.equal(multi.checkbox(2).checked, true);
});

test('individual formatting confirms only the selected partition and can resume without formatting', async () => {
  const ui = fixture({ efi: true, confirmation: true, partial: true });
  ui.select(2);
  ui.$('tm-storage-mode').value = 'format';
  ui.$('tm-storage-mode').onchange();
  ui.$('tm-user').value = 'backup';
  await ui.apply();
  assert.equal(ui.requests.length, 2);
  assert.equal(ui.requests[1].data.partition_id, 'part-id');
  assert.equal(ui.requests[1].data.confirmation, 'one-time');
  assert.doesNotMatch(ui.dialogs[0], /sda1/);
  ui.select(2);
  assert.deepEqual(ui.modes(), ['keep']);
  await ui.apply();
  assert.equal(ui.requests[2].endpoint, '/api/local-disks');
  assert.equal(ui.requests[2].data.disks[0].uuid, 'new-volume');
});

test('a disconnected saved resource keeps its settings when it rejoins the disk group', async () => {
  const ui = fixture({ saved: true, disconnected: true });
  assert.equal(ui.$('local-disk-rows').children[2].children[0].textContent, 'Недоступные сохранённые ресурсы');
  assert.equal(ui.checkbox(3).checked, true);
  await ui.reconnect();
  assert.equal(ui.$('local-disk-rows').children.length, 2);
  assert.equal(ui.checkbox(0).checked, true);
  assert.equal(ui.checkbox(1).checked, true);
  assert.equal(ui.requests.length, 0);
});

test('resume after page refresh only sends the existing format operation ID', async () => {
  const ui = fixture({ disconnected: true });
  await ui.report({
    id: 12, status: 'formatted', stage: 'mounting', disk: 'sda', uuid: 'data',
    profile: { enabled: true, share: 'TimeMachine', user: 'backup' }, error: 'Mount service unavailable',
    started_at: Date.now() - 5000, finished_at: Date.now(),
  });
  const resume = ui.$('disk-format-resume');
  assert.equal(resume.classList.contains('hidden'), false);
  assert.match(ui.$('disk-format-message').textContent, /Mount service unavailable/);
  await resume.onclick();
  assert.deepEqual(ui.requests, [{ endpoint: '/api/local-disks/format/resume', data: { id: 12 } }]);
  assert.equal(ui.dialogs.length, 0);
  assert.equal(resume.classList.contains('hidden'), true);
});

test('forget requires confirmation and leaves the active Time Machine visible', async () => {
  for (const confirmation of [false, true]) {
    const ui = fixture({ saved: true, otherDisks: [{ uuid: 'outdated', directory: 'USB-Old' }],
      forgettable: ['outdated'], confirmation });
    const rows = ui.$('local-disk-rows');
    const forget = rows.children[3].children[5].children[0].children[0];
    assert.equal(forget.textContent, 'Забыть ресурс');
    await forget.onclick();
    assert.deepEqual(ui.requests, confirmation ? [{ endpoint: '/api/local-disks/forget', data: { uuid: 'outdated' } }] : []);
    assert.equal(rows.children.length, confirmation ? 2 : 4);
    assert.equal(ui.checkbox(1).checked, true);
    assert.match(ui.dialogs[0], /USB-Old/);
  }
});

test('forget is hidden in read-only mode and refreshes the list on reconnect', async () => {
  const readOnly = fixture({ saved: true, disconnected: true, forgettable: ['data'], readonly: true });
  assert.equal(readOnly.$('local-disk-rows').children[3].children[5].children[0].children.length, 0);
  const ui = fixture({ saved: true, disconnected: true, forgettable: ['data'], confirmation: true, forgetConflict: true });
  const rows = ui.$('local-disk-rows');
  await rows.children[3].children[5].children[0].children[0].onclick();
  assert.equal(rows.children.length, 2);
  assert.equal(ui.checkbox(1).checked, true);
  assert.match(ui.$('disk-message').textContent, /connected or still published/);
});
