'use strict';

const tmEndpoint = '/api/time-machine';
const diskEndpoint = '/api/local-disks';
const diskDrafts = new Map();
const diskSMARTChecks = new Set();
const diskSMARTRows = new Map();
let diskSMARTRevision = 0;
let diskState;
let diskLoading = false;
let diskForgetting = false;
let activeDisk = '';
let tmBrowsePath = '';
let backupSetup;
let setupRecovery;

const formatNames = { ext4: 'ext4', hfsplus: 'HFS+', ntfs: 'NTFS' };
const filesystemNames = new Map([
  ...Object.entries(formatNames),
  ['ntfs3', 'NTFS'],
  ['vfat', 'FAT'],
  ['exfat', 'exFAT'],
  ['apfs', 'APFS'],
]);
const formatHelp = {
  ext4: 'Для резервного копирования через роутер.',
  hfsplus: 'При подключении к Mac откройте образ sparsebundle в Finder.',
  ntfs: 'Mac может читать диск, а Windows — копировать файлы образа sparsebundle.',
};

function tmOption(value, label) {
  const option = document.createElement('option');
  option.value = value;
  option.textContent = label;
  return option;
}

function diskVolume(uuid) {
  return (diskState.volumes || []).find((volume) => volume.uuid.toLowerCase() === uuid);
}

function savedDisk(uuid) {
  return (diskState.disks || []).find((disk) => disk.uuid.toLowerCase() === uuid);
}

function diskEdit(uuid) {
  const saved = savedDisk(uuid);
  return diskDrafts.get(uuid) || {
    uuid,
    publish: !!saved?.publish,
    time_machine: saved?.time_machine ? { ...saved.time_machine } : undefined,
  };
}

function suggestBackupShare() {
  const base = 'TimeMachine';
  const profiles = new Map((diskState.disks || []).map((disk) => [disk.uuid.toLowerCase(), disk.time_machine]));
  for (const [uuid, draft] of diskDrafts) profiles.set(uuid, draft.time_machine);
  const occupied = new Set([
    diskState.share,
    ...Object.values(diskState.occupied_folder_shares || {}),
    ...Array.from(profiles.values()).filter((profile) => profile?.enabled).map((profile) => profile.share),
  ].filter(Boolean).map((name) => name.toLowerCase()));
  let name = base;
  for (let i = 2; occupied.has(name.toLowerCase()); i++) name = base + '-' + i;
  return name;
}

function diskCell(row, content) {
  const cell = row.insertCell();
  if (content instanceof Node) cell.append(content);
  else cell.textContent = content;
}

function smbAddress(label, url) {
  const line = document.createElement('div');
  line.className = 'hint smb-address';
  line.textContent = label + ' — ';
  const link = document.createElement('a');
  link.href = url;
  link.textContent = url;
  line.append(link);
  return line;
}

function diskCheckbox(label, checked, disabled, onChange) {
  const box = document.createElement('input');
  box.type = 'checkbox';
  box.checked = checked;
  box.disabled = disabled;
  box.setAttribute('aria-label', label);
  box.onchange = () => onChange(box.checked);
  return box;
}

function mountForDevice(device, volumes) {
  if (!device) return undefined;
  const mapped = volumes.find((volume) => volume.device === device.name);
  if (mapped) return mapped;
  const matches = volumes.filter((volume) => device.uuid && volume.uuid.toLowerCase() === device.uuid.toLowerCase());
  return matches.length === 1 && !matches[0].device ? matches[0] : undefined;
}

function backupTarget(disk, partition, volume, whole = false) {
  const uuid = volume?.uuid?.toLowerCase() || (!disk && partition?.uuid?.toLowerCase()) || '';
  const label = whole ? disk.name : [partition?.name, volume?.label || partition?.label].filter(Boolean).join(' · ') ||
    volume?.mount_point || uuid;
  const key = whole ? 'disk:' + disk.name : 'volume:' + (volume?.mount_point || partition?.name || uuid);
  return { disk, partition, volume, uuid, whole, label, key };
}

function canKeepVolume({ volume, uuid, whole, disk, partition }) {
  if (setupRecovery?.uuid === uuid && diskFormatStatus?.stage === 'cleaning') return false;
  return !!(uuid && volume && !volume.readonly && !volume.reason &&
    (!whole || disk.id && !partition?.reason && partition?.uuid?.toLowerCase() === uuid));
}

function canFormatTarget({ disk, partition, uuid, whole }) {
  if (uuid && setupRecovery?.uuid === uuid) return false;
  if (!disk?.id || !(diskState.format_inventory?.formats || []).some((format) => !format.reason)) return false;
  if (whole) return true;
  return !!(partition?.id && partition.name !== disk.name && !savedDisk(partition.uuid?.toLowerCase())?.time_machine?.enabled);
}

function toggleTimeMachine(target, enabled) {
  if (enabled) {
    openBackupSetup(target);
    return;
  }
  if (backupSetup?.key === target.key) {
    closeBackupSetup();
    return;
  }
  const edit = diskEdit(target.uuid);
  edit.time_machine.enabled = false;
  delete edit.time_machine.migration;
  diskDrafts.set(target.uuid, edit);
  if (activeDisk === target.uuid) activeDisk = '';
  renderLocalDisks();
  showBackupEditor();
}

function timeMachineChoice(target, allowed) {
  const active = !!diskEdit(target.uuid).time_machine?.enabled;
  const selected = backupSetup?.key === target.key;
  return diskCheckbox('Time Machine — ' + target.label, active || selected,
    backupSetup ? !selected : !active && !allowed, (enabled) => toggleTimeMachine(target, enabled));
}

function renderVolumeRow(rows, target, grouped, saved) {
  const { uuid, volume, partition, label } = target;
  const edit = diskEdit(uuid);
  const report = diskState.diagnostics?.[uuid];
  const available = !!(uuid && volume && (!volume.reason || volume.readonly && volume.reason === 'USB volume is mounted read-only'));
  const row = rows.insertRow();
  const location = document.createElement('div');
  if (grouped) location.className = 'usb-partition';
  location.textContent = label;
  if (saved?.directory) {
    location.textContent = saved.directory;
    const identifier = document.createElement('div');
    identifier.className = 'hint';
    identifier.textContent = saved.uuid;
    location.append(identifier);
  }
  if (volume?.mount_point && label !== volume.mount_point) {
    const mount = document.createElement('div');
    mount.className = 'hint';
    mount.textContent = volume.mount_point;
    location.append(mount);
  }
  diskCell(row, location);
  diskCell(row, volume?.total ? fmtBytes(volume.free) + ' / ' + fmtBytes(volume.total) :
    partition?.size ? fmtBytes(partition.size) : '—');
  const filesystem = partition?.filesystem || volume?.filesystem;
  diskCell(row, filesystem && filesystem !== 'fuseblk' && filesystem !== 'ufsd'
    ? filesystemNames.get(filesystem) || filesystem : '—');
  diskCell(row, uuid ? diskCheckbox(t('Публиковать по SMB') + ' — ' + label, edit.publish,
    !!backupSetup || !available && !edit.publish, (publish) => {
      edit.publish = publish;
      if (!publish && edit.time_machine?.enabled) {
        edit.time_machine.enabled = false;
        if (activeDisk === uuid) activeDisk = '';
      }
      diskDrafts.set(uuid, edit);
      renderLocalDisks();
      showBackupEditor();
    }) : '—');
  const backupControls = document.createElement('div');
  backupControls.className = 'usb-backup-controls';
  backupControls.append(timeMachineChoice(target, canKeepVolume(target) || canFormatTarget(target)));
  if (edit.time_machine?.enabled) {
    const configure = document.createElement('button');
    configure.className = 'btn usb-action';
    configure.type = 'button';
    configure.dataset.tmDisk = uuid;
    configure.setAttribute('aria-controls', 'tm-form');
    updateConfigureButton(configure);
    configure.disabled = !!backupSetup;
    configure.onclick = () => {
      activeDisk = activeDisk === uuid ? '' : uuid;
      showBackupEditor();
      if (!activeDisk) return;
      $('tm-form').scrollIntoView({ block: 'nearest' });
      $('tm-folder').focus({ preventScroll: true });
    };
    backupControls.append(configure);
  }
  diskCell(row, backupControls);
  const status = [];
  if (report?.disk === 'ready') status.push(t('Time Machine доступен'));
  if (report?.disk_error) status.push(t(report.disk_error));
  else if (volume?.reason || partition?.reason) status.push(t(volume?.reason || partition.reason));
  else if (!volume) status.push(t(partition ? 'Раздел не смонтирован' : 'Том недоступен'));
  if (setupRecovery?.uuid === uuid) status.push(t('Продолжить настройку Time Machine'));
  if (diskDrafts.has(uuid)) status.push(t('Есть изменения'));
  const details = document.createElement('div');
  details.textContent = status.join(' · ') || t('Доступен');
  if (volume && report?.smb === 'running') {
    if (report.publication_smb_url) details.append(smbAddress(t('Адрес SMB'), report.publication_smb_url));
    if (report.disk === 'ready' && report.smb_url) details.append(smbAddress('Time Machine', report.smb_url));
  }
  if (saved && !diskState.readonly && diskState.forgettable_disks?.some((candidate) => candidate.toLowerCase() === uuid)) {
    const forget = document.createElement('button');
    forget.className = 'btn usb-action usb-forget';
    forget.type = 'button';
    forget.textContent = t('Забыть ресурс');
    forget.disabled = !!backupSetup || diskForgetting;
    forget.onclick = () => forgetLocalDisk(saved);
    details.append(forget);
  }
  diskCell(row, details);
  diskCell(row, '—');
}

async function checkDiskSMART(disk) {
  const id = disk.smart_id;
  if (diskSMARTChecks.has(id)) return;
  diskSMARTChecks.add(id);
  diskSMARTRows.get(id)?.();
  let reading, errorMessage;
  try {
    const query = new URLSearchParams({ disk: disk.name, id });
    reading = await api(diskEndpoint + '/smart?' + query);
  } catch (error) {
    reading = {};
    errorMessage = error.message;
  } finally {
    diskSMARTChecks.delete(id);
  }
  const current = diskState.format_inventory?.disks?.find((item) => item.smart_id === id);
  if (!current) return;
  current.manualSMART = { reading, errorMessage, revision: ++diskSMARTRevision };
  diskSMARTRows.get(id)?.();
}

function renderDiskSMART(row, disk) {
  if (!disk.smart_id) {
    diskCell(row, '—');
    return;
  }
  const cell = row.insertCell();
  const result = document.createElement('div');
  result.className = 'usb-smart-reading';
  result.setAttribute('aria-live', 'polite');
  const button = document.createElement('button');
  button.className = 'btn usb-action';
  button.type = 'button';
  button.onclick = () => checkDiskSMART(disk);
  const error = document.createElement('div');
  error.className = 'hint usb-smart-error';
  error.setAttribute('role', 'status');
  cell.append(result, button, error);

  const update = () => {
    const checking = diskSMARTChecks.has(disk.smart_id);
    const reading = disk.manualSMART?.reading || disk;
    button.disabled = checking;
    button.textContent = checking ? 'Проверяю…' : 'Проверить';
    result.replaceChildren(formatTemperature(reading.temperature_c), ' ', smartHealthBadge(reading));
    error.textContent = checking ? '' : disk.manualSMART?.errorMessage || '';
    applyI18n(cell);
  };
  diskSMARTRows.set(disk.smart_id, update);
  update();
}

function renderLocalDisks() {
  const rows = $('local-disk-rows');
  rows.replaceChildren();
  diskSMARTRows.clear();
  const volumes = diskState.volumes || [];
  const grouped = new Set();
  const connected = new Set(volumes.map((volume) => volume.uuid.toLowerCase()).filter(Boolean));
  for (const disk of diskState.format_inventory?.disks || []) {
    const partitions = disk.partitions || [];
    const rawVolume = !partitions.length && mountForDevice(disk, volumes);
    const devices = partitions.length ? partitions : disk.uuid || rawVolume ? [disk] : [];
    const only = devices.length === 1 ? devices[0] : undefined;
    const target = backupTarget(disk, only, mountForDevice(only, volumes), true);
    const protectedPartition = devices.some((device) => {
      const uuid = mountForDevice(device, volumes)?.uuid || device.uuid;
      return uuid && savedDisk(uuid.toLowerCase())?.time_machine?.enabled;
    });
    const blocked = protectedPartition && !diskEdit(target.uuid).time_machine?.enabled;
    const row = rows.insertRow();
    row.className = 'usb-physical-disk';
    diskCell(row, t('Физический диск') + ' — ' + disk.name);
    diskCell(row, disk.size ? fmtBytes(disk.size) : '—');
    diskCell(row, '—');
    diskCell(row, '—');
    diskCell(row, timeMachineChoice(target, !blocked && (canKeepVolume(target) || canFormatTarget(target))));
    diskCell(row, blocked ? t('Сначала отключите Time Machine для разделов диска.') :
      partitions.length ? t('Разделов на диске') + ' — ' + partitions.length : t('Без разделов'));
    renderDiskSMART(row, disk);
    for (const device of devices) {
      const volume = mountForDevice(device, volumes);
      if (volume) grouped.add(volume);
      renderVolumeRow(rows, backupTarget(disk, device, volume), true);
    }
  }
  for (const volume of volumes) {
    if (!grouped.has(volume)) renderVolumeRow(rows, backupTarget(undefined, undefined, volume), false);
  }
  const unavailable = (diskState.disks || []).filter((disk) => !connected.has(disk.uuid.toLowerCase()));
  if (unavailable.length) {
    const heading = rows.insertRow().insertCell();
    heading.colSpan = 7;
    heading.className = 'usb-unavailable';
    heading.textContent = t('Недоступные сохранённые ресурсы');
    for (const saved of unavailable) renderVolumeRow(rows, backupTarget(undefined, saved), false, saved);
  }
  if (!rows.children.length) {
    const cell = rows.insertRow().insertCell();
    cell.colSpan = 7;
    cell.textContent = t('USB-диски не найдены');
  }
  $('disk-refresh').disabled = !!backupSetup || diskLoading;
  $('tm-import').classList.toggle('hidden', !diskState.legacy || Array.from(diskDrafts.values()).some((disk) => disk.time_machine?.migration));
  $('tm-import').disabled = !!backupSetup;
  if (backupSetup) showFormatHint();
  else $('disk-apply').disabled = diskDrafts.size === 0;
}

async function forgetLocalDisk(disk) {
  if (diskForgetting || diskLoading || diskFormatBusy() || backupSetup || diskState.readonly) return;
  const uuid = disk.uuid.toLowerCase();
  const name = disk.directory || disk.time_machine?.share || disk.uuid;
  const message = t('Забыть ресурс «%s»?').replace('%s', name) + '\n\n' +
    t('Настройки SMB, Time Machine и правила доступа этого ресурса будут удалены. Файлы и резервные копии на диске сохранятся.');
  if (!window.confirm(message)) return;
  diskForgetting = true;
  showDiskFormatStatus();
  let result = t('Ресурс удалён из сохранённых настроек.');
  try {
    await api(diskEndpoint + '/forget', { method: 'POST', body: JSON.stringify({ uuid: disk.uuid }) });
    diskDrafts.delete(uuid);
    if (activeDisk === uuid) activeDisk = '';
  } catch (error) {
    result = t(error.message);
  } finally {
    diskForgetting = false;
    showDiskFormatStatus();
    await loadLocalDisks(true);
    $('disk-message').textContent = result;
  }
}

function openBackupSetup(target) {
  const recovery = target.uuid && setupRecovery?.uuid === target.uuid ? setupRecovery : undefined;
  const previous = savedDisk(target.uuid)?.time_machine;
  const suggestedShare = suggestBackupShare();
  const profile = recovery ? { ...recovery.profile } :
    previous ? { ...previous, enabled: true } :
      { enabled: true, folder: '', create_folder: false, share: suggestedShare, user: '', readonly: false, limit_gib: 0, bonjour: true };
  const keep = tmOption('keep', t('Использовать без форматирования'));
  const format = tmOption('format', t(target.whole ? 'Форматировать весь диск' : 'Форматировать раздел'));
  const modes = [];
  if (canKeepVolume(target)) modes.push(keep);
  if (!recovery && canFormatTarget(target)) modes.push(format);
  if (!modes.length) return;
  profile.uuid = '';
  backupSetup = { ...target, profile, shareByMode: { keep: profile.share, format: suggestedShare } };
  $('tm-storage-mode').replaceChildren(...modes);
  $('tm-storage-mode').value = modes[0].value;
  $('tm-storage-mode').disabled = modes.length === 1;
  $('tm-filesystem').value = '';
  updateSetupMode();
  renderLocalDisks();
  $('tm-form').scrollIntoView({ block: 'nearest' });
  $(modes.length > 1 ? 'tm-storage-mode' : backupSetup.mode === 'format' ? 'tm-filesystem' : 'tm-folder').focus({ preventScroll: true });
}

function updateSetupMode() {
  const oldFilesystem = $('tm-filesystem').value;
  const formats = diskState.format_inventory?.formats || [];
  const options = formats.map(({ name, reason }) => {
    const option = tmOption(name, formatNames[name] + (reason ? ' — ' + t(reason) : ''));
    option.disabled = !!reason;
    return option;
  });
  $('tm-filesystem').replaceChildren(...options);
  const available = options.filter((option) => !option.disabled);
  $('tm-filesystem').value = available.find((option) => option.value === oldFilesystem)?.value || available[0]?.value || '';
  if (backupSetup.mode) backupSetup.shareByMode[backupSetup.mode] = backupSetup.profile.share;
  backupSetup.mode = $('tm-storage-mode').value;
  backupSetup.profile.share = backupSetup.shareByMode[backupSetup.mode];
  const keep = backupSetup.mode === 'keep';
  activeDisk = keep ? backupSetup.uuid : '';
  if (!keep) {
    backupSetup.profile.readonly = false;
    backupSetup.profile.create_folder = !!backupSetup.profile.folder;
  }
  $('tm-filesystem-field').classList.toggle('hidden', keep);
  showFormatHint();
  showBackupEditor();
}

function showFormatHint() {
  const keep = backupSetup.mode === 'keep';
  const filesystem = $('tm-filesystem').value;
  $('disk-apply').disabled = keep ? !canKeepVolume(backupSetup) : !filesystem || diskDrafts.size > 0;
  const hints = [];
  if (keep && !diskEdit(backupSetup.uuid).publish) hints.push(t('Том также будет опубликован по SMB.'));
  if (!keep) {
    if (backupSetup.whole && backupSetup.disk.partitions.length > 1) {
      hints.push(t('На диске несколько разделов. Для выбора всего диска требуется форматирование.'));
    }
    if (diskDrafts.size) hints.push(t('Примените другие изменения USB-дисков перед форматированием.'));
    hints.push(t(formatHelp[filesystem] || 'На роутере нет доступных файловых систем для форматирования.'));
  }
  $('tm-format-hint').textContent = hints.join(' ');
}

function closeBackupSetup() {
  backupSetup = undefined;
  activeDisk = '';
  $('tm-setup').classList.add('hidden');
  renderLocalDisks();
  showBackupEditor();
}

async function loadLocalDisks(force = false) {
  if (diskLoading || diskForgetting || backupSetup || !force && diskDrafts.size) return;
  diskLoading = true;
  const smartRevision = diskSMARTRevision;
  $('disk-refresh').disabled = true;
  try {
    const incoming = await api(diskEndpoint);
    if (backupSetup) return;
    if (!incoming.legacy && Array.from(diskDrafts.values()).some((disk) => disk.time_machine?.migration)) {
      incoming.legacy = diskState.legacy;
    }
    if (diskSMARTRevision !== smartRevision) {
      const recentChecks = new Map((diskState.format_inventory?.disks || [])
        .filter((disk) => disk.manualSMART?.revision > smartRevision)
        .map((disk) => [disk.smart_id, disk.manualSMART]));
      for (const disk of incoming.format_inventory?.disks || []) {
        const check = recentChecks.get(disk.smart_id);
        if (check) disk.manualSMART = check;
      }
    }
    diskState = incoming;
    $('disk-message').textContent = t(diskState.inventory_error || '');
    renderLocalDisks();
    showBackupEditor();
    return true;
  } catch (error) {
    $('disk-message').textContent = t(error.message);
    return false;
  } finally {
    diskLoading = false;
    $('disk-refresh').disabled = !!backupSetup;
  }
}

function renderBackupUsers(profile) {
  const users = (diskState.users || []).filter((user) => profile.readonly || !user.readonly);
  const options = users.map((user) => tmOption(user.name, user.name));
  if (profile.user && !users.some((user) => user.name === profile.user)) {
    const legacy = savedDisk(activeDisk)?.time_machine;
    if (legacy && !legacy.smb_user && legacy.user === profile.user) {
      options.push(tmOption(legacy.user, legacy.user));
    }
  }
  $('tm-user').replaceChildren(tmOption('', t('Выберите пользователя SMB')), ...options);
  $('tm-user').value = options.some((option) => option.value === profile.user) ? profile.user : '';
  $('tm-no-users').classList.toggle('hidden', options.length !== 0);
}

function updateConfigureButton(button) {
  const expanded = !backupSetup && button.dataset.tmDisk === activeDisk;
  button.setAttribute('aria-expanded', String(expanded));
  button.textContent = t(expanded ? 'Скрыть настройки' : 'Настроить');
}

function showBackupEditor() {
  const backup = backupSetup?.profile || activeDisk && diskEdit(activeDisk).time_machine;
  $('tm-form').classList.toggle('hidden', !backup?.enabled);
  for (const button of $('local-disk-rows').querySelectorAll('[data-tm-disk]')) updateConfigureButton(button);
  $('tm-directory-picker').classList.add('hidden');
  $('tm-details').classList.add('hidden');
  $('tm-message').textContent = '';
  if (!backup?.enabled) return;
  const volume = diskVolume(activeDisk);
  const migration = backup.migration;
  const label = backupSetup?.label || volume?.label || volume?.device;
  $('tm-title').textContent = label && label.toLowerCase() !== 'time machine' ? 'Time Machine — ' + label : 'Time Machine';
  $('tm-legacy-target').textContent = migration ? diskState.legacy.target : volume?.mount_point || '';
  $('tm-folder').value = backup.folder || '';
  $('tm-share').value = backup.share;
  $('tm-limit').value = backup.limit_gib || 0;
  $('tm-write').checked = !backup.readonly;
  $('tm-bonjour').checked = !!backup.bonjour;
  $('tm-create').checked = !!backup.create_folder;
  for (const id of ['tm-share', 'tm-folder', 'tm-create', 'tm-browse', 'tm-write', 'tm-user']) {
    $(id).disabled = !!migration;
  }
  if (backupSetup) {
    for (const id of ['tm-browse', 'tm-write']) $(id).disabled = backupSetup.mode !== 'keep';
  }
  updateCreateFolderControl(!!migration);
  $('tm-setup').classList.toggle('hidden', !backupSetup);
  $('tm-check').classList.toggle('hidden', backupSetup?.mode === 'format');
  $('tm-diagnostics').classList.toggle('hidden', !!backupSetup);
  $('tm-setup-cancel').classList.toggle('hidden', !backupSetup);
  $('tm-migration').classList.toggle('hidden', !migration);
  if (migration) {
    $('tm-owner').checked = migration.change_owner;
    $('tm-bundle').replaceChildren(
      tmOption('', t('Выберите резервную копию')),
      ...diskState.legacy.bundles.map((bundle) => tmOption(bundle, bundle)),
    );
    $('tm-bundle').value = migration.bundle;
  }
  renderBackupUsers(backup);
  showOwnershipPath();
}

function updateCreateFolderControl(migration) {
  const named = !!$('tm-folder').value;
  const formatting = backupSetup?.mode === 'format';
  const create = $('tm-create');
  create.disabled = migration || formatting || !named;
  if (create.disabled) create.checked = named && formatting;
}

function readBackupEditor() {
  const edit = backupSetup ? { time_machine: backupSetup.profile } : diskEdit(activeDisk);
  const backup = edit.time_machine;
  const migration = backup.migration;
  updateCreateFolderControl(!!migration);
  edit.time_machine = {
    ...backup,
    folder: $('tm-folder').value,
    share: $('tm-share').value.trim(),
    user: migration ? backup.user : $('tm-user').value,
    readonly: !$('tm-write').checked,
    limit_gib: Number($('tm-limit').value || 0),
    bonjour: $('tm-bonjour').checked,
    create_folder: $('tm-create').checked,
  };
  if (migration) {
    edit.time_machine.migration = { bundle: $('tm-bundle').value, change_owner: $('tm-owner').checked };
  }
  if (backupSetup) backupSetup.profile = edit.time_machine;
  else diskDrafts.set(activeDisk, edit);
  return edit.time_machine;
}

function showOwnershipPath() {
  const backup = activeDisk && diskEdit(activeDisk).time_machine;
  const migration = backup?.migration;
  $('tm-bundle').required = !!(migration?.change_owner && diskState.legacy.bundles.length);
  $('tm-owner-path').textContent = migration?.change_owner
    ? [diskState.legacy.target, migration.bundle].filter(Boolean).join(' / ')
    : '';
}

function validateBackupDrafts() {
  const selected = activeDisk;
  for (const [uuid, edit] of diskDrafts) {
    if (!edit.time_machine?.enabled) continue;
    activeDisk = uuid;
    showBackupEditor();
    if (!$('tm-form').reportValidity()) return false;
  }
  activeDisk = selected;
  showBackupEditor();
  return true;
}

async function listBackupFolders(path) {
  const uuid = activeDisk;
  try {
    const folders = await api(tmEndpoint + '/folders?' + new URLSearchParams({ uuid, path }));
    if (activeDisk !== uuid) return;
    tmBrowsePath = path;
    $('tm-current-directory').textContent = path || t('Корень тома');
    $('tm-directories').replaceChildren(...folders.map((name) => tmOption(name, name)));
    $('tm-up').disabled = !path;
    $('tm-enter').disabled = !folders.length;
    $('tm-directory-picker').classList.remove('hidden');
    $('tm-message').textContent = '';
  } catch (error) {
    $('tm-message').textContent = t(error.message);
  }
}

function showBackupDiagnostics(report) {
  const labels = {
    smb: 'Служба SMB', disk: 'USB-том', permissions: 'Права доступа',
    xattr: 'Расширенные атрибуты', limit_gib: 'Лимит копий, ГиБ', smb_url: 'Адрес SMB',
    bonjour: 'Bonjour', disk_error: 'Проверка тома', bonjour_error: 'Проверка Bonjour',
    apply_error: 'Ошибка применения', recovery_error: 'Ошибка восстановления',
  };
  const states = {
    running: 'работает', stopped: 'остановлен', disabled: 'отключено', ready: 'Доступен',
    waiting: 'ожидание', pending: 'ожидает проверки', verified: 'проверено',
    skipped: 'пропущено', published: 'опубликовано',
  };
  $('tm-details').textContent = Object.entries(labels)
    .filter(([key]) => Object.hasOwn(report, key))
    .map(([key, label]) => t(label) + ' — ' + t(states[report[key]] || report[key]))
    .join('\n');
  $('tm-details').classList.remove('hidden');
}

$('disk-refresh').onclick = () => loadLocalDisks(true);
$('tm-storage-mode').onchange = updateSetupMode;
$('tm-filesystem').onchange = showFormatHint;
$('tm-setup-cancel').onclick = closeBackupSetup;
const formatEndpoint = diskEndpoint + '/format';
const formatStages = {
  checking: 'Проверяю диск…',
  withdrawing: 'Снимаю публикации SMB…',
  unmounting: 'Отключаю тома…',
  partitioning: 'Размечаю диск…',
  formatting: 'Форматирую диск…',
  identifying: 'Проверяю файловую систему…',
  cleaning: 'Удаляю настройки прежних томов…',
  mounting: 'Монтирую новый том…',
  publishing: 'Настраиваю Time Machine…',
};
let diskFormatStatus;
let formatPending = false;
let formatUncertain = false;
let formatDisconnected = false;
let formatPoll;
let formatPollPending = false;
let formatSubmission;
let formatResumeFinished;

function diskFormatBusy() {
  return formatPending || formatUncertain || diskFormatStatus?.status === 'running';
}

function showDiskFormatStatus() {
  $('disk-controls').inert = $('tm-form').inert = diskFormatBusy() || diskForgetting;
  const status = diskFormatStatus;
  $('disk-format-status').classList.toggle('hidden', !status);
  if (!status) return;
  const running = status.status === 'running' || formatUncertain;
  $('disk-format-resume').classList.toggle('hidden', diskFormatBusy() || status.status !== 'formatted' || !status.id);
  $('disk-format-resume').disabled = diskForgetting;
  let description = t(formatStages[status.stage] || '');
  switch (status.status) {
  case 'awaiting_confirmation':
    description = t('Форматирование не началось. Для подтверждения запустите проверку повторно.');
    break;
  case 'cancelled':
    description = t('Форматирование отменено. Запись не началась.');
    break;
  case 'not_started':
    description = t('Форматирование не началось.');
    break;
  case 'unknown':
    description = t('Статус операции недоступен. Проверьте состояние диска перед новой попыткой.');
    break;
  case 'interrupted':
    description = t('Операция прервана после начала записи.') + ' ' + description;
    break;
  case 'formatted':
    description = t('Диск отформатирован. Продолжите настройку с новым томом без форматирования.');
    break;
  case 'applied':
    description = t('Диск отформатирован. Ресурс Time Machine добавлен.');
    break;
  }
  if (formatDisconnected) {
    description += ' ' + t('Связь с роутером потеряна. Уточняю состояние операции…');
  }
  if (status.error) description += ' ' + t(status.error);
  const target = status.partition || status.disk;
  const message = (target ? target + ' · ' : '') + description;
  if ($('disk-format-message').textContent !== message) $('disk-format-message').textContent = message;
  $('disk-format-progress').classList.toggle('hidden', !running);
  const seconds = Math.max(0, Math.floor(((status.finished_at || Date.now()) - status.started_at) / 1000));
  const elapsed = Math.floor(seconds / 60) + ':' + String(seconds % 60).padStart(2, '0');
  $('disk-format-elapsed').textContent = status.started_at ? t('Прошло времени') + ' — ' + elapsed : '';
}

$('disk-format-resume').onclick = async () => {
  const previous = diskFormatStatus;
  if (diskFormatBusy() || diskForgetting || previous?.status !== 'formatted' || !previous.id) return;
  formatPending = true;
  formatSubmission = new AbortController();
  diskFormatStatus = { ...previous, status: 'running', error: '', finished_at: undefined };
  formatResumeFinished = previous.finished_at;
  showDiskFormatStatus();
  scheduleFormatPoll();
  try {
    const result = await api(formatEndpoint + '/resume', {
      method: 'POST', body: JSON.stringify({ id: previous.id }), signal: formatSubmission.signal,
    });
    diskFormatStatus = { ...previous, ...result };
  } catch (error) {
    if (diskFormatStatus.status === 'running') {
      if (!error.status || [502, 503, 504].includes(error.status)) formatUncertain = formatDisconnected = true;
      else diskFormatStatus = { ...previous, error: error.message };
    }
  } finally {
    formatPending = false;
    formatSubmission = undefined;
    formatResumeFinished = undefined;
    showDiskFormatStatus();
    if (!diskFormatBusy()) await finishDiskFormatView(diskFormatStatus);
    else scheduleFormatPoll();
    if (typeof loadSMBConflicts === 'function') loadSMBConflicts();
  }
};

function scheduleFormatPoll() {
  clearTimeout(formatPoll);
  if (diskFormatBusy()) formatPoll = setTimeout(restoreDiskFormatStatus, 1000);
}

async function restoreDiskFormatStatus() {
  if (formatPollPending) return;
  const previous = diskFormatStatus;
  formatPollPending = true;
  try {
    const status = await api(formatEndpoint + '/status', { signal: AbortSignal.timeout(4000) });
    if (diskFormatStatus !== previous) return;
    if (!status.id) {
      if (!formatPending && diskFormatBusy()) {
        formatUncertain = formatDisconnected = false;
        diskFormatStatus = { ...previous, status: 'unknown', finished_at: Date.now() };
        if (backupSetup) closeBackupSetup();
        await loadLocalDisks(true);
      } else if (diskFormatBusy()) formatDisconnected = true;
      return;
    }
    if (formatPending && (!formatSubmission || status.id !== previous?.id || status.status === 'awaiting_confirmation' ||
        status.finished_at && status.finished_at === formatResumeFinished)) return;
    if (formatUncertain && status.status === 'awaiting_confirmation' &&
        (!previous?.id || status.id === previous.id) && Date.now() - status.finished_at < 180000) return;
    if (previous?.status === 'cancelled' && previous.id === status.id && status.status === 'awaiting_confirmation') return;
    const changed = previous?.id !== status.id || previous.status !== status.status;
    formatDisconnected = false;
    formatUncertain = false;
    diskFormatStatus = status;
    if (formatPending && status.status !== 'running') formatSubmission?.abort();
    if (changed && !formatPending && !diskFormatBusy()) {
      $('disk-message').textContent = '';
      showDiskFormatStatus();
      await finishDiskFormatView(status);
    }
  } catch {
    if (diskFormatBusy()) formatDisconnected = true;
  } finally {
    formatPollPending = false;
    showDiskFormatStatus();
    scheduleFormatPoll();
  }
}

async function finishDiskFormatView(status, profile) {
  if (status.status === 'formatted' && status.uuid && (profile || status.profile)) {
    setupRecovery = { uuid: status.uuid, profile: profile || status.profile };
  }
  if (status.status === 'applied') setupRecovery = undefined;
  if (['interrupted', 'formatted', 'applied'].includes(status.status)) {
    const sameTarget = backupSetup?.disk && backupSetup.disk.name === status.disk &&
      (backupSetup.whole ? !status.partition : backupSetup.partition?.name === status.partition);
    if (backupSetup?.mode === 'format' && (profile || sameTarget)) closeBackupSetup();
    await loadLocalDisks(true);
  }
}

async function applyDiskFormat(setup, profile) {
  const request = {
    disk: setup.disk.name, disk_id: setup.disk.id, format: $('tm-filesystem').value, time_machine: profile,
  };
  if (!setup.whole) {
    request.partition = setup.partition.name;
    request.partition_id = setup.partition.id;
  }
  const send = (body, signal) => api(formatEndpoint, { method: 'POST', body: JSON.stringify(body), signal });
  const target = { disk: request.disk, partition: request.partition, status: 'running', stage: 'checking', started_at: Date.now() };
  let confirmed = false;
  $('disk-message').textContent = '';
  $('tm-message').textContent = '';
  formatPending = true;
  formatDisconnected = false;
  diskFormatStatus = target;
  showDiskFormatStatus();
  try {
    const preview = await send(request);
    target.id = preview.id;
    const affected = preview.devices.map((part) => [part.name, part.label, part.filesystem, fmtBytes(part.size)].filter(Boolean).join(' · '));
    const summary = [
      t('Все данные на выбранных томах будут удалены.'),
      t('Физический диск') + ' — ' + preview.disk.name + ' · ' + fmtBytes(preview.disk.size),
      t('Будут стёрты') + ' — ' + affected.join(', '),
      t('Файловая система') + ' — ' + formatNames[preview.format],
      t('Будут сняты публикации SMB') + ' — ' + (preview.publications?.join(', ') || '—'),
    ];
    if (setup.whole) summary.splice(1, 0, t('Таблица разделов будет заменена. Будет создан один раздел GPT.'));
    if (preview.devices.some((device) => device.uuid && savedDisk(device.uuid.toLowerCase()))) {
      summary.push(t('Настройки прежних томов будут удалены после успешного форматирования.'));
    }
    if (!window.confirm(summary.join('\n\n'))) {
      diskFormatStatus = { ...target, status: 'cancelled', finished_at: Date.now() };
      return;
    }
    confirmed = true;
    formatSubmission = new AbortController();
    target.started_at = Date.now();
    scheduleFormatPoll();
    const result = await send({ ...request, confirmation: preview.confirmation }, formatSubmission.signal);
    diskFormatStatus = { ...target, finished_at: Date.now(), ...result };
    formatDisconnected = false;
    showDiskFormatStatus();
    await finishDiskFormatView(result, profile);
  } catch (error) {
    if (confirmed && diskFormatStatus !== target && diskFormatStatus.id === target.id && diskFormatStatus.status !== 'running') {
      await finishDiskFormatView(diskFormatStatus, profile);
    } else if (confirmed && (!error.status || [502, 503, 504].includes(error.status))) {
      formatUncertain = formatDisconnected = true;
    } else {
      diskFormatStatus = { ...target, status: 'not_started', error: error.message, finished_at: Date.now() };
      formatDisconnected = false;
    }
  } finally {
    formatSubmission = undefined;
    formatPending = false;
    showDiskFormatStatus();
    scheduleFormatPoll();
    if (typeof loadSMBConflicts === 'function' && diskFormatStatus?.error) loadSMBConflicts();
  }
}

async function applyBackupSetup() {
  if (backupSetup.mode === 'format') $('disk-message').textContent = '';
  if (!$('tm-form').reportValidity()) return;
  const setup = backupSetup;
  const profile = readBackupEditor();
  if (setup.mode === 'format') return applyDiskFormat(setup, profile);
  const section = $('smb-disks');
  section.inert = true;
  try {
    const edit = { uuid: setup.uuid, publish: true, time_machine: { ...profile, uuid: setup.uuid } };
    if (setup.whole) edit.whole_disk = { name: setup.disk.name, id: setup.disk.id };
    const changes = new Map(diskDrafts);
    changes.set(setup.uuid, edit);
    await api(diskEndpoint, { method: 'POST', body: JSON.stringify({ disks: Array.from(changes.values()) }) });
    diskDrafts.clear();
    if (setupRecovery?.uuid === activeDisk) {
      setupRecovery = undefined;
      diskFormatStatus = undefined;
      showDiskFormatStatus();
    }
    closeBackupSetup();
    await loadLocalDisks(true);
    $('disk-message').textContent = t('Ресурс Time Machine добавлен.');
  } catch (error) {
    $('tm-message').textContent = t(error.message);
  } finally {
    section.inert = false;
  }
}
$('disk-apply').onclick = async () => {
  if (diskFormatBusy()) return;
  if (backupSetup) return applyBackupSetup();
  if (!validateBackupDrafts()) return;
  const section = $('smb-disks');
  section.inert = true;
  $('disk-message').textContent = t('Применяю настройки USB-дисков…');
  try {
    await api(diskEndpoint, {
      method: 'POST',
      body: JSON.stringify({ disks: Array.from(diskDrafts.values()) }),
    });
    diskDrafts.clear();
    if (await loadLocalDisks(true) && !diskState.inventory_error) {
      $('disk-message').textContent = t('Сохранено.');
    }
  } catch (error) {
    $('disk-message').textContent = t(error.message);
  } finally {
    section.inert = false;
  }
};

$('tm-import').onclick = () => {
  const legacy = diskState.legacy;
  if (!(diskState.users || []).some((user) => user.name === legacy.profile.user && !user.readonly)) {
    $('disk-message').textContent = t('Для переноса нужен включённый пользователь SMB с правом записи.');
    return;
  }
  activeDisk = legacy.profile.uuid.toLowerCase();
  const edit = diskEdit(activeDisk);
  edit.time_machine = {
    ...legacy.profile,
    migration: { bundle: legacy.bundles.length === 1 ? legacy.bundles[0] : '', change_owner: false },
  };
  diskDrafts.set(activeDisk, edit);
  renderLocalDisks();
  showBackupEditor();
};

$('tm-cancel-import').onclick = () => {
  const edit = diskEdit(activeDisk);
  if (edit.publish === !!savedDisk(activeDisk)?.publish) diskDrafts.delete(activeDisk);
  else {
    delete edit.time_machine;
    diskDrafts.set(activeDisk, edit);
  }
  activeDisk = '';
  renderLocalDisks();
  showBackupEditor();
};

$('tm-form').onsubmit = (event) => event.preventDefault();
$('tm-form').addEventListener('input', (event) => {
  if (event.target.id === 'tm-directories') return;
  const profile = readBackupEditor();
  if (event.target.id === 'tm-write') {
    renderBackupUsers(profile);
    readBackupEditor();
  }
  showOwnershipPath();
  renderLocalDisks();
});

$('tm-browse').onclick = () => listBackupFolders($('tm-folder').value);
$('tm-up').onclick = () => listBackupFolders(tmBrowsePath.split('/').slice(0, -1).join('/'));
$('tm-enter').onclick = () => listBackupFolders([tmBrowsePath, $('tm-directories').value].filter(Boolean).join('/'));
$('tm-select-directory').onclick = () => {
  $('tm-folder').value = tmBrowsePath;
  $('tm-directory-picker').classList.add('hidden');
  readBackupEditor();
  renderLocalDisks();
};

$('tm-check').onclick = () => {
  if (!$('tm-form').reportValidity()) return;
  const uuid = activeDisk;
  const profile = { ...(backupSetup?.profile || diskEdit(uuid).time_machine), uuid };
  const results = {
    connected: 'Подключение SMB проверено.',
    preflight: 'Том и права проверены. Примените настройки.',
    check_in_finder: 'Проверьте подключение через Finder.',
    ownership_pending: 'Права будут проверены после смены владельца.',
    permissions_pending: 'При применении выбранный пользователь получит право записи в этот каталог.',
  };
  runButtonAction([$('tm-check'), $('tm-diagnostics')], $('tm-message'), 'Проверяю подключение Time Machine…', async () => {
    const result = await api(tmEndpoint + '/check?uuid=' + encodeURIComponent(uuid), {
      method: 'POST', body: JSON.stringify(profile),
    });
    if (activeDisk === uuid) $('tm-message').textContent = t(results[result.status] || result.status);
  });
};

$('tm-diagnostics').onclick = () => {
  const uuid = activeDisk;
  runButtonAction([$('tm-diagnostics'), $('tm-check')], $('tm-message'), 'Загрузка настроек…', async () => {
    const report = await api(tmEndpoint + '/diagnostics?uuid=' + encodeURIComponent(uuid));
    if (activeDisk === uuid) {
      $('tm-message').textContent = '';
      showBackupDiagnostics(report);
    }
  });
};
