import test from 'node:test';
import assert from 'node:assert/strict';
import vm from 'node:vm';
import {readFileSync} from 'node:fs';

const read = file => readFileSync(new URL('../../internal/webui/static/'+file,import.meta.url),'utf8');
const jobs = read('recording_pages.js');
const ui = read('workspace.js');

function backdropHarness() {
  const createElement = (id, modal = false) => ({
    id, open: !!modal, listeners: new Map(), attrs: {},
    addEventListener(name, fn) { this.listeners.set(name, fn); },
    setAttribute(name, value) { this.attrs[name] = value; },
    getAttribute() { return ''; },
    getBoundingClientRect() { return {left: 100, top: 100, right: 300, bottom: 300}; },
    dispatch(name, event = {}) { this.listeners.get(name)?.(event); },
    close() { this.open = false; },
    focus() {},
  });
  const names = ['workspaceCommand', 'recordDetailDialog', 'channelDialog', 'channelGroupDialog', 'deleteRecordDialog'];
  const dialogs = names.map(id => createElement(id, true));
  const ids = new Map(dialogs.map(el => [el.id, el]));
  const optional = new Set(['workspaceDensityToggle','densitySelect','mobileNavToggle','mobileNavBackdrop','appSidebar']);
  const get = id => {
    if (optional.has(id)) return null;
    if (!ids.has(id)) ids.set(id, createElement(id));
    return ids.get(id);
  };
  const document = {
    documentElement: {dataset: {}, style: {}},
    getElementById: get,
    querySelectorAll: selector => selector === 'dialog' ? dialogs : [],
    querySelector: () => null,
    addEventListener() {},
  };
  const window = {matchMedia: () => ({matches: false})};
  vm.runInNewContext(ui, {document, window}, {filename: 'workspace.js'});
  return {dialogs, get};
}

function event(modal, x, y, button = 0, target = modal) {
  return {target, clientX: x, clientY: y, button};
}

test('backdrop click closes real dialogs, while the player remains a workspace page', () => {
  assert.match(read('index.html'), /id="view-watch"/);
  assert.doesNotMatch(read('index.html'), /<dialog id="videoDialog"/);
  const {dialogs} = backdropHarness();
  for (const modal of dialogs) {
    assert.equal(modal.attrs.closedby, 'closerequest');
    modal.dispatch('pointerdown', event(modal, 150, 150));
    modal.dispatch('click', event(modal, 150, 150));
    assert.equal(modal.open, true, `${modal.id}: inner click closed it`);

    modal.dispatch('pointerdown', event(modal, 150, 150));
    modal.dispatch('click', event(modal, 50, 50));
    assert.equal(modal.open, true, `${modal.id}: drag from inside closed it`);

    modal.dispatch('pointerdown', event(modal, 50, 50));
    modal.dispatch('click', event(modal, 150, 150));
    assert.equal(modal.open, true, `${modal.id}: drag into dialog closed it`);

    modal.dispatch('pointerdown', event(modal, 50, 50));
    modal.dispatch('pointercancel');
    modal.dispatch('click', event(modal, 50, 50));
    assert.equal(modal.open, true, `${modal.id}: pointercancel did not reset`);

    modal.dispatch('pointerdown', event(modal, 50, 50, 2));
    modal.dispatch('click', event(modal, 50, 50, 2));
    assert.equal(modal.open, true, `${modal.id}: right click closed it`);

    modal.dispatch('pointerdown', event(modal, 50, 50));
    modal.dispatch('click', event(modal, 50, 50));
    assert.equal(modal.open, false, `${modal.id}: backdrop click did not close it`);
  }
  assert.match(ui, /close\.addEventListener\('click', \(\) => dialog\.close\(\)\)/);
  assert.match(read('app.js'), /if\(event\.key!=='Escape'\|\|event\.defaultPrevented\)return/);
});

test('resolved jobs move into history; user can explicitly acknowledge a record or operation',()=>{
  assert.match(jobs,/resolved:'Ошибка закрыта'/);
  assert.match(jobs,/btn\('Отметить решённым','resolve'/);
  assert.match(jobs,/api\('\/api\/jobs\/resolve','POST',body\)/);
  assert.match(jobs,/data-record-id/);
  assert.match(jobs,/data-job-id/);
  assert.match(jobs,/loadSystemStats\(true\)/);
  assert.match(read('app.js'),/navFailedJobs'\)\.addEventListener\('click'/);
});
