// CAD exchange files and DXF drawings, shown in the model viewer.
import * as THREE from 'three';
import DxfParser from 'dxf-parser';
import { show as showModel } from './model.js';
import { t, progress, fetchBuffer } from './shell.js';

export async function show(ctx) {
  await showModel(ctx, async () => {
    const buffer = await fetchBuffer(ctx.url);
    progress(1, t('parsing'));
    return { object: ctx.ext === 'dxf' ? drawing(new TextDecoder().decode(buffer)) : await solids(ctx.ext, new Uint8Array(buffer)) };
  });
}

// OpenCascade is large and its own file, loaded only for these formats.
async function solids(ext, data) {
  await new Promise((resolve, reject) => {
    const script = document.createElement('script');
    script.src = new URL('occt/occt-import-js.js', import.meta.url).href;
    script.onload = resolve;
    script.onerror = () => reject(new Error(t('unsupported')));
    document.head.append(script);
  });
  const occt = await window.occtimportjs({ locateFile: (name) => new URL(`occt/${name}`, import.meta.url).href });
  const read = { step: 'ReadStepFile', stp: 'ReadStepFile', iges: 'ReadIgesFile', igs: 'ReadIgesFile', brep: 'ReadBrepFile' }[ext];
  const result = occt[read](data, null);
  if (!result.success || !result.meshes.length) throw new Error(t('empty'));
  const group = new THREE.Group();
  for (const mesh of result.meshes) {
    const geometry = new THREE.BufferGeometry();
    geometry.setAttribute('position', new THREE.Float32BufferAttribute(mesh.attributes.position.array, 3));
    if (mesh.attributes.normal) geometry.setAttribute('normal', new THREE.Float32BufferAttribute(mesh.attributes.normal.array, 3));
    geometry.setIndex(mesh.index.array);
    if (!mesh.attributes.normal) geometry.computeVertexNormals();
    // Black means the file never chose a colour.
    const color = mesh.color?.some((v) => v > 0) ? new THREE.Color(...mesh.color) : new THREE.Color(0x7f8798);
    group.add(new THREE.Mesh(geometry, new THREE.MeshStandardMaterial({ color, metalness: 0.2, roughness: 0.55, side: THREE.DoubleSide })));
  }
  return group;
}

function drawing(source) {
  const dxf = new DxfParser().parseSync(source);
  const points = [];
  const segment = (a, b) => points.push(a.x, a.y, a.z || 0, b.x, b.y, b.z || 0);
  const path = (list, closed) => {
    for (let i = 1; i < list.length; i++) segment(list[i - 1], list[i]);
    if (closed && list.length > 2) segment(list[list.length - 1], list[0]);
  };
  const arc = (c, radius, from, to) => {
    const sweep = to > from ? to - from : to - from + Math.PI * 2;
    path(Array.from({ length: 49 }, (_, i) => {
      const a = from + (sweep * i) / 48;
      return { x: c.x + radius * Math.cos(a), y: c.y + radius * Math.sin(a), z: c.z };
    }));
  };
  const add = (entity, depth) => {
    switch (entity.type) {
      case 'LINE':
        path(entity.vertices);
        break;
      case 'LWPOLYLINE':
      case 'POLYLINE':
        path(entity.vertices, entity.shape);
        break;
      case 'CIRCLE':
        arc(entity.center, entity.radius, 0, Math.PI * 2);
        break;
      case 'ARC':
        arc(entity.center, entity.radius, entity.startAngle, entity.endAngle);
        break;
      case 'SPLINE':
        path(entity.fitPoints?.length ? entity.fitPoints : entity.controlPoints || []);
        break;
      case '3DFACE':
      case 'SOLID':
        path(entity.vertices || entity.points, true);
        break;
      case 'INSERT': {
        // A placed block: its entities moved, scaled and turned.
        const block = dxf.blocks?.[entity.name];
        if (!block?.entities || depth > 4) break;
        const start = points.length;
        for (const child of block.entities) add(child, depth + 1);
        const turn = THREE.MathUtils.degToRad(entity.rotation || 0);
        const cos = Math.cos(turn), sin = Math.sin(turn);
        for (let i = start; i < points.length; i += 3) {
          const x = (points[i] - (block.position?.x || 0)) * (entity.xScale || 1);
          const y = (points[i + 1] - (block.position?.y || 0)) * (entity.yScale || 1);
          points[i] = x * cos - y * sin + entity.position.x;
          points[i + 1] = x * sin + y * cos + entity.position.y;
        }
        break;
      }
    }
  };
  for (const entity of dxf.entities) add(entity, 0);
  if (!points.length) throw new Error(t('empty'));
  const geometry = new THREE.BufferGeometry();
  geometry.setAttribute('position', new THREE.Float32BufferAttribute(points, 3));
  return new THREE.LineSegments(geometry, new THREE.LineBasicMaterial({ color: 0x4f7cff }));
}
