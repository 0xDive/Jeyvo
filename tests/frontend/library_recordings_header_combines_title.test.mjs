import test from 'node:test';
import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';

const html=readFileSync('internal/webui/static/index.html','utf8');
const css=readFileSync('internal/webui/static/library_compact.css','utf8');
const app=readFileSync('internal/webui/static/app.js','utf8');
const oneShot=readFileSync('internal/webui/static/one_shot_ui.js','utf8');
const library=html.split('<section id="view-library"')[1]?.split('<section id="view-search"')[0];

test('recordings header combines title, count, navigation and refresh above search',()=>{
  assert.ok(library,'recordings page exists');
  const top=library.match(/<header class="library-topline"[\s\S]*?<\/header>/)?.[0];
  assert.ok(top,'unified header exists');
  for(const id of ['recordingsCount','libraryShowRecords','libraryShowTrash','libraryMetaRefresh'])
    assert.match(top,new RegExp(`id="${id}"`));
  assert.doesNotMatch(library,/jv-next-organizer/);
});

test('every library filter remains present exactly once, favorites are collapsed if empty',()=>{
  const controls=library.slice(library.indexOf('<div class="library-filters"'),library.indexOf('<p id="libraryMetaStatus"'));
  assert.ok(controls,'unified filter row exists');
  for(const id of ['recordingSearch','libraryGridView','recordingChannelFilter','recordingStatusFilter','recordingVerifyFilter',
                   'libraryFolderFilter','libraryTagFilter','libraryOnlyFavorites','libraryViewToggle']){
    assert.match(controls,new RegExp(`id="${id}"`));
    assert.equal((html.match(new RegExp(`id="${id}"`,'g'))||[]).length,1,`duplicate ${id}`);
  }
  assert.match(controls,/id="libraryFavoritesQuick"[^>]*hidden/);
  assert.match(oneShot,/quick\.hidden=!favorites\.length/);
  assert.match(oneShot,/if\(!favorites\.length\)quick\.open=false/);
  assert.match(oneShot,/el\('libraryMetaStatus'\)\.hidden=true/);
  assert.match(oneShot,/el\('libraryMetaStatus'\)\.hidden=false;error/);
});

test('trash mode hides irrelevant recordings search and count, original server filters remain',()=>{
  assert.match(app,/\$\('libraryToplineActions'\)\.hidden=tab!=='records'/);
  assert.match(app,/\$\('recordingsCount'\)\.hidden=tab!=='records'/);
  assert.match(app,/\$\('libraryRecordsPanel'\)\.hidden=tab!=='records'/);
  assert.match(app,/\$\('trashPanel'\)\.hidden=tab!=='trash'/);
  assert.match(app,/\/api\/library-meta\/browse\?/);
  assert.match(html,/href="\/library_compact.css"/);
  assert.match(css,/@media\(max-width:960px\)/);
  assert.match(css,/@media\(max-width:600px\)/);
  assert.match(css,/library-favorite-toggle input\[type="checkbox"\]/);
});
