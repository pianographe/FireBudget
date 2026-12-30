// Mode sourdine : masque TOUS les montants d'un seul geste (« ••• » à largeur
// stable), persiste dans localStorage, actif dès le chargement. Les courbes
// restent lisibles en relatif (les charts masquent leurs axes eux-mêmes).

import { writable } from 'svelte/store';
import { browser } from '$app/environment';

const KEY = 'fire:sourdine';

const initial = browser ? localStorage.getItem(KEY) === '1' : false;

export const sourdine = writable<boolean>(initial);

sourdine.subscribe((v) => {
  if (browser) localStorage.setItem(KEY, v ? '1' : '0');
});
