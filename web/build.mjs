// Bundles the UI into dist/. Usage: node build.mjs [--watch]
import {cp, rm} from 'node:fs/promises';
import {context} from 'esbuild';

const watch = process.argv.includes('--watch');
const outdir = 'dist';

await rm(outdir, {recursive: true, force: true});
await cp('public', outdir, {recursive: true});

const ctx = await context({
  entryPoints: {app: 'src/main.jsx'},
  outdir,
  bundle: true,
  format: 'iife',
  target: ['es2022'],
  jsx: 'automatic',
  minify: !watch,
  sourcemap: watch ? 'inline' : 'linked',
  define: {'process.env.NODE_ENV': JSON.stringify(watch ? 'development' : 'production')},
  logLevel: 'info',
});

if (watch) {
  await ctx.watch();
} else {
  await ctx.rebuild();
  await ctx.dispose();
}
