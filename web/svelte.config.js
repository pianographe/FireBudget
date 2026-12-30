import adapter from '@sveltejs/adapter-static';
import { vitePreprocess } from '@sveltejs/vite-plugin-svelte';

/** @type {import('@sveltejs/kit').Config} */
const config = {
  preprocess: vitePreprocess(),
  kit: {
    adapter: adapter({
      pages: 'build',
      assets: 'build',
      // "200.html" et pas "index.html" : l'accueil ("/") est lui-même prérendu
      // en build/index.html — adapter-static refuse un fallback qui collide
      // avec une page déjà prérendue (même contrainte qu'academie).
      fallback: '200.html',
      precompress: false,
      strict: true
    }),
    prerender: {
      handleHttpError: 'warn'
    },
    // CSP par hash (pattern academie) : SvelteKit injecte une <meta> CSP par page
    // portant les hash du script inline d'hydratation — donc PAS de 'unsafe-inline'
    // pour les scripts. frame-ancestors n'est pas pris en compte en <meta> : il
    // reste posé côté Go (internal/server/static.go, SecurityHeaders).
    csp: {
      mode: 'hash',
      directives: {
        'default-src': ['self'],
        'script-src': ['self'],
        'style-src': ['self', 'unsafe-inline'],
        'img-src': ['self'],
        'font-src': ['self'],
        'connect-src': ['self'],
        'base-uri': ['self'],
        'form-action': ['self'],
        'object-src': ['none']
      }
    }
  }
};

export default config;
