// Plays a MIDI file with a plain synthesizer and draws its notes.
import { Midi } from '@tonejs/midi';
import { t, ready, fetchBuffer, button, element, showInfo, toggleInfo } from './shell.js';

export async function show(ctx) {
  const midi = new Midi(await fetchBuffer(ctx.url));
  const notes = midi.tracks.flatMap((track, i) => track.notes.map((n) => ({ at: n.time, length: n.duration, pitch: n.midi, loud: n.velocity, track: i, drums: track.channel === 9 })));
  if (!notes.length) throw new Error(t('empty'));
  notes.sort((a, b) => a.at - b.at);
  const duration = midi.duration;
  const low = notes.reduce((v, n) => Math.min(v, n.pitch), 127);
  const high = notes.reduce((v, n) => Math.max(v, n.pitch), 0);

  const canvas = element('canvas', 'roll');
  ctx.stage.append(canvas);
  let position = 0;
  const draw = () => {
    const { clientWidth: w, clientHeight: h } = ctx.stage;
    canvas.width = w * devicePixelRatio;
    canvas.height = h * devicePixelRatio;
    const g = canvas.getContext('2d');
    g.scale(devicePixelRatio, devicePixelRatio);
    const step = (h - 24) / (high - low + 1);
    for (const n of notes) {
      g.fillStyle = `hsl(${(n.track * 67 + 210) % 360} 65% 55%)`;
      g.fillRect((n.at / duration) * w, 12 + (high - n.pitch) * step, Math.max(2, (n.length / duration) * w - 1), Math.max(2, step - 1));
    }
    g.fillStyle = getComputedStyle(document.documentElement).getPropertyValue('--accent');
    g.fillRect((position / duration) * w, 0, 2, h);
  };
  new ResizeObserver(draw).observe(ctx.stage);

  let audio = null;
  let started = 0;
  let next = 0;
  let timer = 0;
  const stop = () => {
    clearInterval(timer);
    audio?.close();
    audio = null;
    play.textContent = t('play');
  };
  // Notes are scheduled a second ahead, so long files start at once.
  const feed = () => {
    position = Math.min(duration, audio.currentTime - started);
    while (next < notes.length && notes[next].at < position + 1) {
      const n = notes[next++];
      if (n.at + n.length < position) continue;
      const osc = audio.createOscillator();
      const gain = audio.createGain();
      const at = started + n.at;
      const end = at + (n.drums ? 0.06 : Math.max(0.05, n.length));
      osc.type = n.drums ? 'square' : 'triangle';
      osc.frequency.value = 440 * 2 ** ((n.pitch - 69) / 12);
      gain.gain.setValueAtTime(0, at);
      gain.gain.linearRampToValueAtTime(n.loud * 0.12, at + 0.01);
      gain.gain.setValueAtTime(n.loud * 0.1, end);
      gain.gain.linearRampToValueAtTime(0, end + 0.08);
      osc.connect(gain).connect(audio.destination);
      osc.start(at);
      osc.stop(end + 0.1);
    }
    draw();
    if (position >= duration) {
      position = 0;
      stop();
      draw();
    }
  };
  const play = button(t('play'), () => {
    if (audio) return stop();
    audio = new AudioContext();
    started = audio.currentTime - position;
    next = 0;
    play.textContent = t('pause');
    timer = setInterval(feed, 50);
  });
  canvas.addEventListener('click', (event) => {
    const playing = !!audio;
    stop();
    position = (event.offsetX / ctx.stage.clientWidth) * duration;
    draw();
    if (playing) play.click();
  });

  const clock = (s) => `${Math.floor(s / 60)}:${String(Math.floor(s % 60)).padStart(2, '0')}`;
  showInfo([
    [t('duration'), clock(duration)],
    [t('tracks'), String(midi.tracks.filter((track) => track.notes.length).length)],
    [t('notes'), notes.length.toLocaleString()],
    ['BPM', String(Math.round(midi.header.tempos[0]?.bpm || 120))],
  ]);
  button(t('info'), toggleInfo);
  ready();
}
