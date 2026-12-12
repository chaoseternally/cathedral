import test from 'node:test';
import assert from 'node:assert/strict';
import { createSSRApp, defineComponent, h } from 'vue';
import { renderToString } from 'vue/server-renderer';
import { createPluginHost } from '../src/plugins/pluginHost.ts';
import { pluginHostKey } from '../src/plugins/context.ts';
import type { WorkspaceContext } from '../src/context.ts';
import { loadSfc, srcUrl } from './sfc.ts';

const workspace = {} as WorkspaceContext;

function labelled(text: string) {
  return defineComponent({
    props: { label: { type: String, default: '' } },
    setup: (props) => () => h('span', {}, `${text}:${props.label}`),
  });
}

test('PluginSlot renders registered sub-slot items in order with context', async () => {
  const { component, cleanup } = await loadSfc('../src/plugins/PluginSlot.vue', {
    specifiers: { './context': srcUrl('plugins/context.ts') },
  });
  try {
    const host = createPluginHost(workspace);
    const git = host.createApi('cathedral-git');
    git.registerSlotItem('cathedral-git:diff-toolbar', {
      id: 'stage',
      order: 2,
      component: labelled('stage'),
    });
    git.registerSlotItem('cathedral-git:diff-toolbar', {
      id: 'refresh',
      order: 1,
      component: labelled('refresh'),
    });
    git.registerSlotItem('unrelated', { id: 'nope', component: labelled('nope') });

    const app = createSSRApp(component, {
      name: 'cathedral-git:diff-toolbar',
      context: { label: 'diff.ts' },
    });
    app.provide(pluginHostKey, host);
    const html = await renderToString(app);
    assert.match(html, /refresh:diff\.ts/);
    assert.match(html, /stage:diff\.ts/);
    assert.ok(html.indexOf('refresh') < html.indexOf('stage'));
    assert.doesNotMatch(html, /nope/);

    host.deactivatePlugin('cathedral-git');
    const app2 = createSSRApp(component, { name: 'cathedral-git:diff-toolbar' });
    app2.provide(pluginHostKey, host);
    const empty = await renderToString(app2);
    assert.doesNotMatch(empty, /refresh|stage/);
    host.dispose();
  } finally {
    cleanup();
  }
});
