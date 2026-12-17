import { bindDocumentLanguage } from './i18n';
import '@fontsource-variable/geist';
import '@fontsource-variable/geist-mono';
import { createApp } from 'vue';
import Root from './Root.vue';
import './ui/tokens.css';
import './styles.css';

bindDocumentLanguage();
createApp(Root).mount('#app');
