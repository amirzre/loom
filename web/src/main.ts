import { mount } from 'svelte';
import '@fontsource/inter/latin-400.css';
import '@fontsource/inter/latin-500.css';
import '@fontsource/inter/latin-600.css';
import '@fontsource/jetbrains-mono/latin-400.css';
import '@fontsource/jetbrains-mono/latin-500.css';
import './app.css';
import App from './App.svelte';

try {
  document.documentElement.dataset.theme =
    localStorage.getItem('loom.theme') === 'light' ? 'light' : 'dark';
} catch {
  // Theme persistence is optional when storage is unavailable.
}

mount(App, { target: document.getElementById('app')! });
