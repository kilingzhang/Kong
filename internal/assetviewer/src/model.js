import * as THREE from 'three';
import { OrbitControls } from 'three/addons/controls/OrbitControls.js';
import { RoomEnvironment } from 'three/addons/environments/RoomEnvironment.js';
import { MeshoptDecoder } from 'three/addons/libs/meshopt_decoder.module.js';
import { GLTFLoader } from 'three/addons/loaders/GLTFLoader.js';
import { DRACOLoader } from 'three/addons/loaders/DRACOLoader.js';
import { KTX2Loader } from 'three/addons/loaders/KTX2Loader.js';
import { OBJLoader } from 'three/addons/loaders/OBJLoader.js';
import { MTLLoader } from 'three/addons/loaders/MTLLoader.js';
import { STLLoader } from 'three/addons/loaders/STLLoader.js';
import { PLYLoader } from 'three/addons/loaders/PLYLoader.js';
import { FBXLoader } from 'three/addons/loaders/FBXLoader.js';
import { ColladaLoader } from 'three/addons/loaders/ColladaLoader.js';
import { TDSLoader } from 'three/addons/loaders/TDSLoader.js';
import { ThreeMFLoader } from 'three/addons/loaders/3MFLoader.js';
import { AMFLoader } from 'three/addons/loaders/AMFLoader.js';
import { USDLoader } from 'three/addons/loaders/USDLoader.js';
import { VRMLLoader } from 'three/addons/loaders/VRMLLoader.js';
import { VTKLoader } from 'three/addons/loaders/VTKLoader.js';
import { VOXLoader } from 'three/addons/loaders/VOXLoader.js';
import { PCDLoader } from 'three/addons/loaders/PCDLoader.js';
import { XYZLoader } from 'three/addons/loaders/XYZLoader.js';
import { LWOLoader } from 'three/addons/loaders/LWOLoader.js';
import { MD2Loader } from 'three/addons/loaders/MD2Loader.js';
import { BVHLoader } from 'three/addons/loaders/BVHLoader.js';
import { KMZLoader } from 'three/addons/loaders/KMZLoader.js';
import { TGALoader } from 'three/addons/loaders/TGALoader.js';
import { DDSLoader } from 'three/addons/loaders/DDSLoader.js';
import { t, progress, ready, fail, fetchBuffer, button, toggle, control, element, showInfo, toggleInfo } from './shell.js';

// Formats modelled with Z pointing up by convention.
const zUpFormats = new Set(['stl', '3mf', 'amf']);

export async function show(ctx, source) {
  const renderer = new THREE.WebGLRenderer({ antialias: true, alpha: true });
  renderer.setPixelRatio(Math.min(devicePixelRatio, 2));
  renderer.toneMapping = THREE.NeutralToneMapping;
  renderer.domElement.className = 'scene';
  ctx.stage.append(renderer.domElement);

  const scene = new THREE.Scene();
  const pmrem = new THREE.PMREMGenerator(renderer);
  scene.environment = pmrem.fromScene(new RoomEnvironment(), 0.04).texture;
  const sun = new THREE.DirectionalLight(0xffffff, 1.2);
  sun.position.set(3, 5, 4);
  scene.add(sun, new THREE.HemisphereLight(0xffffff, 0x445066, 0.3));

  const camera = new THREE.PerspectiveCamera(45, 1, 0.01, 100);
  const controls = new OrbitControls(camera, renderer.domElement);

  // Frames are drawn only when something changed.
  let dirty = true;
  const invalidate = () => { dirty = true; };
  controls.addEventListener('change', invalidate);

  const missing = new Set();
  const manager = new THREE.LoadingManager();
  manager.onError = (url) => {
    if (!url.startsWith('blob:') && !url.startsWith('data:')) missing.add(decodeURIComponent(url.split('/').pop()));
    invalidate();
  };
  // Textures arrive after the model: draw again as they do.
  manager.onProgress = invalidate;
  let pending = 0;
  let settled = () => {};
  const { itemStart, itemEnd } = manager;
  manager.itemStart = (url) => { pending += 1; itemStart(url); };
  manager.itemEnd = (url) => { pending -= 1; itemEnd(url); };
  manager.onLoad = () => { invalidate(); settled(); };
  manager.addHandler(/\.tga$/i, new TGALoader(manager));
  manager.addHandler(/\.dds$/i, new DDSLoader(manager));

  // A caller that already built the object passes it in.
  const loaded = source ? await source(manager) : await load(ctx, manager, renderer);
  loaded.idle = () => pending === 0;
  const { object } = loaded;
  const clips = loaded.animations || object.animations || [];

  const holder = new THREE.Group();
  holder.add(object);
  scene.add(holder);

  // A skeleton is framed where its first animation puts it.
  if (clips.length) {
    const pose = new THREE.AnimationMixer(object);
    pose.clipAction(clips[0]).play();
    pose.update(0);
  }

  let grid = null;
  let radius = 1;
  let showGrid = true;
  let zUp = zUpFormats.has(ctx.ext);

  function frame() {
    holder.rotation.x = zUp ? -Math.PI / 2 : 0;
    holder.updateMatrixWorld(true);
    const box = bounds(object);
    const size = box.getSize(new THREE.Vector3());
    const center = box.getCenter(new THREE.Vector3());
    radius = Math.max(size.length() / 2, 1e-4);
    const vertical = THREE.MathUtils.degToRad(camera.fov) / 2;
    const horizontal = Math.atan(Math.tan(vertical) * camera.aspect);
    const distance = (radius / Math.sin(Math.min(vertical, horizontal))) * 1.05;
    camera.position.copy(center).add(new THREE.Vector3(0.6, 0.45, 1).normalize().multiplyScalar(distance));
    camera.near = distance / 1000;
    camera.far = distance * 100;
    camera.updateProjectionMatrix();
    controls.target.copy(center);
    controls.update();

    if (grid) {
      scene.remove(grid);
      grid.dispose();
    }
    const step = Math.pow(10, Math.floor(Math.log10(radius)));
    const cells = Math.max(4, Math.ceil((radius * 4) / step));
    const line = ctx.dark ? 0x3a3d46 : 0xc9ccd6;
    grid = new THREE.GridHelper(cells * step, cells, line, line);
    grid.position.set(center.x, box.min.y, center.z);
    grid.visible = showGrid;
    scene.add(grid);
    invalidate();
    return size;
  }

  function resize() {
    const { clientWidth: w, clientHeight: h } = ctx.stage;
    if (!w || !h) return;
    renderer.setSize(w, h, false);
    camera.aspect = w / h;
    camera.updateProjectionMatrix();
    invalidate();
  }
  new ResizeObserver(resize).observe(ctx.stage);
  resize();
  const size = frame();

  const stats = measure(object);
  const rows = [];
  const add = (key, value) => { if (value) rows.push([t(key), value.toLocaleString()]); };
  add('triangles', stats.triangles);
  add('vertices', stats.vertices);
  add('meshes', stats.meshes);
  add('materials', stats.materials);
  add('textures', stats.textures);
  add('bones', stats.bones);
  add('animations', clips.length);
  rows.push([t('size'), [size.x, size.y, size.z].map(round).join(' × ')]);
  // A texture that never loaded would paint its surface black.
  const report = () => showInfo(rows, missing.size ? [`${t('missing')}: ${[...missing].join(', ')}`] : []);
  settled = () => {
    dropMissingTextures(object);
    report();
    invalidate();
  };
  report();
  if (loaded.idle()) settled();
  // On a narrow pane the card would cover the model; the button brings it back.
  if (ctx.stage.clientWidth < 420) toggleInfo();

  button(t('reset'), frame);
  toggle(t('grid'), true, (on) => { showGrid = on; grid.visible = on; invalidate(); });
  if (stats.triangles) {
    toggle(t('wireframe'), false, (on) => { eachMaterial(object, (m) => { m.wireframe = on; }); invalidate(); });
    const normals = new THREE.MeshNormalMaterial({ side: THREE.DoubleSide });
    toggle(t('normals'), false, (on) => { scene.overrideMaterial = on ? normals : null; invalidate(); });
  }
  if (stats.bones) {
    const skeleton = new THREE.SkeletonHelper(object);
    skeleton.visible = !stats.triangles;
    scene.add(skeleton);
    toggle(t('skeleton'), skeleton.visible, (on) => { skeleton.visible = on; invalidate(); });
  }
  toggle(t('zup'), zUp, (on) => { zUp = on; frame(); });
  toggle(t('rotate'), false, (on) => { controls.autoRotate = on; invalidate(); });
  button(t('info'), toggleInfo);

  const player = clips.length ? animate(object, clips, invalidate) : null;

  const timer = new THREE.Timer();
  renderer.setAnimationLoop((time) => {
    timer.update(time);
    const delta = timer.getDelta();
    if (player && player.update(delta)) dirty = true;
    if (controls.autoRotate) controls.update(delta);
    if (!dirty) return;
    dirty = false;
    renderer.render(scene, camera);
  });
  renderer.domElement.addEventListener('webglcontextlost', () => fail(new Error(t('gpuLost'))));
  ready();
}

function animate(object, clips, invalidate) {
  const mixer = new THREE.AnimationMixer(object);
  let action = null;
  let playing = true;

  const select = element('select');
  clips.forEach((clip, i) => select.append(new Option(clip.name || `${t('animations')} ${i + 1}`, String(i))));
  const scrub = element('input');
  scrub.type = 'range';
  scrub.min = '0';
  scrub.max = '1000';

  const choose = (index) => {
    if (action) action.stop();
    action = mixer.clipAction(clips[index]);
    action.play();
    mixer.update(0);
    invalidate();
  };
  select.addEventListener('change', () => choose(Number(select.value)));
  const play = button(t('pause'), () => {
    playing = !playing;
    play.textContent = playing ? t('pause') : t('play');
  });
  if (clips.length > 1) control(select);
  control(scrub);
  scrub.addEventListener('input', () => {
    playing = false;
    play.textContent = t('play');
    action.time = (Number(scrub.value) / 1000) * action.getClip().duration;
    mixer.update(0);
    invalidate();
  });
  choose(0);

  return {
    update(delta) {
      if (!playing) return false;
      mixer.update(delta);
      const duration = action.getClip().duration;
      if (duration > 0) scrub.value = String(Math.round(((action.time % duration) / duration) * 1000));
      return true;
    },
  };
}

// load returns { object, animations? } for the file's format.
async function load(ctx, manager, renderer) {
  const { url, ext } = ctx;
  const base = url.slice(0, url.lastIndexOf('/') + 1);
  const buffer = await fetchBuffer(url);
  const text = () => new TextDecoder().decode(buffer);
  progress(1, t('parsing'));

  switch (ext) {
    case 'glb':
    case 'gltf':
    case 'vrm': {
      const draco = new DRACOLoader(manager).setDecoderPath(new URL('draco/', import.meta.url).href);
      const ktx2 = new KTX2Loader(manager).setTranscoderPath(new URL('basis/', import.meta.url).href).detectSupport(renderer);
      const gltf = await new GLTFLoader(manager)
        .setDRACOLoader(draco)
        .setKTX2Loader(ktx2)
        .setMeshoptDecoder(MeshoptDecoder)
        .parseAsync(buffer, base);
      return { object: gltf.scene, animations: gltf.animations };
    }
    case 'obj': {
      const source = text();
      const loader = new OBJLoader(manager);
      const library = /^mtllib\s+(.+?)\s*$/m.exec(source);
      if (library) {
        try {
          const materials = await new MTLLoader(manager)
            .setPath(base)
            .setResourcePath(base)
            .loadAsync(encodeURIComponent(library[1]));
          materials.preload();
          loader.setMaterials(materials);
        } catch {
          // Without its material library the mesh still shows.
          manager.onError(base + library[1]);
        }
      }
      return { object: loader.parse(source) };
    }
    case 'stl':
      return { object: solid(new STLLoader(manager).parse(buffer)) };
    case 'ply':
      return { object: solid(new PLYLoader(manager).parse(buffer)) };
    case 'drc':
      return { object: solid(await parseDraco(manager, buffer)) };
    case 'vtk':
    case 'vtp':
      return { object: solid(new VTKLoader(manager).parse(buffer, base)) };
    case 'fbx':
      return { object: new FBXLoader(manager).parse(buffer, base) };
    case 'dae': {
      const collada = new ColladaLoader(manager).parse(text(), base);
      return { object: collada.scene, animations: collada.scene.animations };
    }
    case '3ds':
      return { object: new TDSLoader(manager).setResourcePath(base).parse(buffer, base) };
    case '3mf':
      return { object: new ThreeMFLoader(manager).parse(buffer) };
    case 'amf':
      return { object: new AMFLoader(manager).parse(buffer) };
    case 'usd':
    case 'usda':
    case 'usdc':
    case 'usdz':
      return { object: new USDLoader(manager).parse(buffer) };
    case 'wrl':
    case 'vrml':
      return { object: new VRMLLoader(manager).parse(text(), base) };
    case 'vox':
      return { object: new VOXLoader(manager).parse(buffer).scene };
    case 'pcd':
      return { object: new PCDLoader(manager).parse(buffer) };
    case 'xyz':
      return { object: solid(new XYZLoader(manager).parse(text())) };
    case 'lwo': {
      const group = new THREE.Group();
      group.add(...new LWOLoader(manager).parse(buffer, base, ctx.name).meshes);
      return { object: group };
    }
    case 'md2': {
      const geometry = new MD2Loader(manager).parse(buffer);
      const mesh = new THREE.Mesh(geometry, standard(false));
      return { object: mesh, animations: geometry.animations };
    }
    case 'bvh': {
      const bvh = new BVHLoader(manager).parse(text());
      const group = new THREE.Group();
      group.add(bvh.skeleton.bones[0]);
      return { object: group, animations: [bvh.clip] };
    }
    case 'kmz':
      return { object: new KMZLoader(manager).parse(buffer).scene };
    default:
      throw new Error(t('unsupported'));
  }
}

function parseDraco(manager, buffer) {
  const draco = new DRACOLoader(manager).setDecoderPath(new URL('draco/', import.meta.url).href);
  return new Promise((resolve, reject) => draco.parse(buffer, resolve, (error) => reject(new Error(error && error.message ? error.message : t('unsupported')))));
}

function standard(vertexColors) {
  return new THREE.MeshStandardMaterial({
    color: vertexColors ? 0xffffff : 0x7f8798,
    vertexColors,
    metalness: 0.1,
    roughness: 0.6,
    side: THREE.DoubleSide,
  });
}

// solid wraps a bare geometry as a shaded mesh, or as points when it has no
// faces.
function solid(geometry) {
  const colored = !!geometry.attributes.color;
  const points = !geometry.index && !geometry.attributes.normal;
  if (points) {
    geometry.computeBoundingSphere();
    return new THREE.Points(geometry, new THREE.PointsMaterial({
      size: geometry.boundingSphere.radius / 250,
      color: colored ? 0xffffff : 0x8a90a0,
      vertexColors: colored,
    }));
  }
  if (!geometry.attributes.normal) geometry.computeVertexNormals();
  return new THREE.Mesh(geometry, standard(colored));
}

function bounds(object) {
  const box = new THREE.Box3().setFromObject(object);
  if (box.isEmpty()) {
    // A skeleton alone has no geometry to measure.
    const at = new THREE.Vector3();
    object.traverse((node) => box.expandByPoint(node.getWorldPosition(at)));
  }
  if (box.isEmpty() || !Number.isFinite(box.getSize(new THREE.Vector3()).length())) {
    throw new Error(t('empty'));
  }
  return box;
}

function eachMaterial(object, apply) {
  object.traverse((node) => {
    for (const material of [].concat(node.material || [])) apply(material);
  });
}

function dropMissingTextures(object) {
  eachMaterial(object, (material) => {
    for (const [key, value] of Object.entries(material)) {
      if (value && value.isTexture && !value.image && !value.mipmaps?.length) {
        material[key] = null;
        // White is what a texture tints: alone it would wash the shape out.
        if (key === 'map' && material.color?.getHex() === 0xffffff) material.color.setHex(0x7f8798);
        material.needsUpdate = true;
      }
    }
  });
}

function measure(object) {
  const stats = { triangles: 0, vertices: 0, meshes: 0, materials: 0, textures: 0, bones: 0 };
  const materials = new Set();
  const textures = new Set();
  object.traverse((node) => {
    if (node.isBone) stats.bones += 1;
    const position = node.geometry && node.geometry.attributes.position;
    if (!position) return;
    const instances = node.isInstancedMesh ? node.count : 1;
    stats.vertices += position.count * instances;
    if (node.isMesh) {
      stats.meshes += 1;
      stats.triangles += Math.round(((node.geometry.index || position).count / 3) * instances);
    }
  });
  eachMaterial(object, (material) => {
    materials.add(material);
    for (const value of Object.values(material)) {
      if (value && value.isTexture) textures.add(value);
    }
  });
  stats.materials = materials.size;
  stats.textures = textures.size;
  return stats;
}

function round(value) {
  return Number(value.toPrecision(3)).toLocaleString();
}
