import {copyFile} from 'node:fs/promises';
import {build} from 'esbuild';

await build({
  entryPoints: ['src/App.jsx'],
  outfile: 'dist/app.js',
  bundle: true,
  minify: true,
  logLevel: 'info',
});

await Promise.all(['index.html', 'style.css'].map(name => copyFile(name, 'dist/' + name)));
