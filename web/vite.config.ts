import react from '@vitejs/plugin-react';
import { defineConfig, type Plugin } from 'vite';

// The mermaid modules a README diagram may load (src/pluginreadme.ts mermaidKinds): the light
// diagram types and the dagre layout. Every other dynamic import mermaid makes (mindmap,
// architecture, elk, cytoscape, katex, ...) becomes a rejected promise, so its chunk is never
// emitted: the UI is embedded in the one binary every agent downloads.
const mermaidKept = /^(flowDiagram|sequenceDiagram|classDiagram-v2|stateDiagram-v2|ganttDiagram|dagre)-[A-Z0-9]+\.mjs$/;

function mermaidLight(): Plugin {
  return {
    name: 'hearth-mermaid-light',
    apply: 'build',
    transform(code, id) {
      if (!/[\\/]node_modules[\\/](mermaid|@mermaid-js)[\\/]/.test(id)) {
        return null;
      }
      // Register no elk layouts: a diagram that asks for one falls back to dagre.
      const out = code.replace('...elkLayoutLoaders()', '').replace(/\bimport\(\s*(["'])([^"']+)\1\s*\)/g, (all, _q, spec: string) => {
        const base = spec.split('/').pop() ?? '';
        return mermaidKept.test(base) ? all : `Promise.reject(new Error(${JSON.stringify(`not in this build: ${base}`)}))`;
      });
      return out === code ? null : { code: out, map: null };
    },
  };
}

// The hub serves the built UI from internal/hub/webui (copied there by `task build`).
export default defineConfig({
  plugins: [react(), mermaidLight()],
  // `npm run dev` talks to a hub running locally on its default HTTP port.
  server: {
    proxy: { '/api': 'http://localhost:7080' },
  },
  build: {
    outDir: 'dist',
    emptyOutDir: true,
  },
});
