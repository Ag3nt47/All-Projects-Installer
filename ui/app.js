'use strict';

const get = id => document.getElementById(id);
const cards = new Map();
let session = '';
let pending = false;
let current;
let actionError = '';

function ring(element, percent, stage) {
  const working = ['Resolving', 'Downloading', 'Verifying', 'Installing'].includes(stage);
  const failed = stage === 'Failed';
  const done = ['Complete', 'Files ready'].includes(stage);
  const deg = (failed ? 100 : Math.max(0, percent)) * 3.6;
  const color = failed || (working && percent >= 0 && percent < 33) ? '#ff4d4d'
    : done || percent >= 100 ? '#2fe38a'
    : working && percent >= 0 ? '#ffb020' : '#1f9cff';
  element.className = 'ring' + (working ? ' working' : '') + (failed ? ' failed' : '') + (done ? ' done' : '');
  element.style.setProperty('--angle', deg + 'deg');
  element.style.setProperty('--ring-color', color);
  element.textContent = failed ? '!' : percent >= 0 ? percent + '%' : '…';
  element.setAttribute('aria-label', percent >= 0 ? stage + ', ' + percent + ' percent' : stage);
}

function render(state) {
  current = state;
  const count = state.projects.length;
  const outcomes = Object.values(state.status);
  const complete = outcomes.filter(item => item.stage === 'Complete').length;
  const files = outcomes.filter(item => item.stage === 'Files ready').length;
  const failed = outcomes.filter(item => item.stage === 'Failed').length;
  const processed = complete + files + failed;
  get('summary').textContent = state.discovering ? 'Discovering projects' : state.busy ? 'Installing projects'
    : count ? count + (count === 1 ? ' project' : ' projects') : 'No projects loaded';
  const description = state.discovering ? 'Connecting to GitHub' : outcomes.length
    ? complete + ' installed · ' + files + ' files ready · ' + failed + ' failed'
    : 'Public repositories · ' + state.platform;
  if (get('details').textContent !== description) get('details').textContent = description;
  ring(get('overall'), state.discovering || !outcomes.length ? -1 : Math.round(100 * processed / count),
    state.busy || state.discovering ? 'Resolving' : failed ? 'Failed' : processed ? 'Complete' : 'Ready');
  get('root').textContent = state.root;
  get('error').textContent = actionError || state.error;
  get('error').hidden = !get('error').textContent;
  get('start').disabled = pending || state.discovering || state.busy || !count;
  get('start').textContent = failed && !state.busy ? 'Retry incomplete projects' : 'Install all projects';
  get('refresh').disabled = pending || state.discovering || state.busy;
  get('exit').disabled = pending || state.busy;

  const activeCards = new Set();
  for (const project of state.projects) {
    activeCards.add(project.name);
    let card = cards.get(project.name);
    if (!card) {
      card = get('card').content.firstElementChild.cloneNode(true);
      const link = card.querySelector('a');
      link.href = 'https://github.com/Ag3nt47/' + encodeURIComponent(project.name);
      link.textContent = project.name;
      get('projects').append(card);
      cards.set(project.name, card);
    }
    const item = state.status[project.name];
    ring(card.querySelector('.ring'), item ? item.percent : 0, item ? item.stage : 'Ready');
    card.querySelector('.stage').textContent = item ? item.stage : project.mode;
    const metrics = card.querySelector('.metrics');
    const progress = (label, value) => value === null ? '' : label + ' ' + (value < 0 ? '…' : value + '%');
    metrics.textContent = item ? [progress('Download', item.download), progress('Install', item.install)].filter(Boolean).join(' · ') : '';
    metrics.hidden = !metrics.textContent;
    card.querySelector('.note').textContent = item ? item.message : project.note;
  }
  for (const [name, card] of cards) {
    if (!activeCards.has(name)) {
      card.remove();
      cards.delete(name);
    }
  }
}

async function poll() {
  const response = await fetch('/api/state');
  if (!response.ok) throw new Error('Cannot reach the installer');
  render(await response.json());
}

async function action(name) {
  if (pending) return;
  pending = true;
  actionError = '';
  if (current) render(current);
  try {
    const response = await fetch('/api/' + name, {method: 'POST', headers: {'X-Installer-Token': session}});
    if (!response.ok) throw new Error((await response.text()).trim());
    if (name === 'quit') {
      document.querySelector('main').replaceChildren();
      const end = document.createElement('h1');
      end.textContent = 'Installer closed';
      document.querySelector('main').append(end);
      return;
    }
    await poll();
  } catch (error) {
    actionError = error.message;
  } finally {
    pending = false;
    if (current && (name !== 'quit' || actionError)) render(current);
  }
}

get('start').onclick = () => action('install');
get('refresh').onclick = () => action('refresh');
get('folder').onclick = () => action('folder');
get('exit').onclick = () => action('quit');

async function connect() {
  try {
    session = await (await fetch('/api/session')).text();
    await poll();
  } catch (error) {
    get('error').hidden = false;
    get('error').textContent = error.message;
  }
  setInterval(() => poll().catch(() => {}), 500);
}

connect();

const canvas = get('stars');
const context = canvas.getContext('2d');
const reduced = matchMedia('(prefers-reduced-motion: reduce)');
const stars = Array.from({length: 190}, (_, index) => ({
  radius: .03 + Math.random() * .95,
  offset: index % 3 * Math.PI * 2 / 3 + Math.random() * .5,
  size: .4 + Math.random() * 1.2,
  hot: index % 9 === 0
}));

function paint(time) {
  const w = canvas.width;
  const h = canvas.height;
  context.clearRect(0, 0, w, h);
  for (const s of stars) {
    const angle = s.offset + s.radius * 7 + (reduced.matches ? 0 : time * .00005);
    const radius = s.radius * Math.max(w, h) * .75;
    const x = w * .6 + Math.cos(angle) * radius;
    const y = h * .38 + Math.sin(angle) * radius * .62;
    context.fillStyle = s.hot ? '#ff7a1a' : '#7acbff';
    context.globalAlpha = .25 + .45 * s.radius;
    context.fillRect(x, y, s.size, s.size);
  }
}

function resize() {
  canvas.width = innerWidth;
  canvas.height = innerHeight;
  paint(0);
}
window.addEventListener('resize', resize);
resize();
setInterval(() => { if (!document.hidden && !reduced.matches) paint(performance.now()); }, 33);
