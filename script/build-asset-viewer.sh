#!/bin/sh
# Rebuild the offline asset viewer in internal/assetviewer/web from its
# sources. Needs only Go, curl and tar; the built files are committed.
set -eu
repo=$(cd "$(dirname "$0")/.." && pwd)
src="$repo/internal/assetviewer/src"
web="$repo/internal/assetviewer/web"
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

fetch() { # name version sha1 [url]
	base=${1##*/}
	mkdir -p "$work/node_modules/$1"
	curl -fsSL "${4:-https://registry.npmjs.org/$1/-/$base-$2.tgz}" -o "$work/$base.tgz"
	echo "$3  $work/$base.tgz" | shasum -a 1 -c - >/dev/null
	tar -xzf "$work/$base.tgz" -C "$work/node_modules/$1" --strip-components=1
}

fetch three 0.188.0 879daea3c8c4236dc03ad440dc9cb06702d70b43
fetch ag-psd 34.2.8 bffff59031e042b4240a6391fc8e0cd07f9022bd
fetch base64-js 1.5.1 1b1b440160a5bf7ad40b650f095963481903930a
fetch pako 2.1.0 266cc37f98c7d883545d11335c00fbd4062c9a86
fetch fzstd 0.1.1 a3da29f2fff45070ca90073f866d97e0c56a4a52
fetch fflate 0.8.4 a30a20ba2cadec377d4a029cb9e530e9af10c880
fetch libarchive.js 2.0.2 777ece0c3b931a439319f63550f82319efd67663
fetch docx-preview 0.4.1 257f03a118fef747d35967a0b79cc4ea98605bf4
fetch jszip 3.10.2 9fee8cfaaffb601f6c8796ecc522e4f81cbe88bf
fetch hyparquet 1.35.3 6bed0dc85c703de7051a762a01afc21f707cdda7
fetch hyparquet-compressors 1.1.5 54ec2cd4463e7a9984c9f5e8fd967e47c76f46f2
fetch hysnappy 1.1.1 30b688c94f6537e418f8b502a7e65cdc0b942341
fetch occt-import-js 0.0.23 1916aacd5b228e92da5de631ae048ca152281778
fetch @tonejs/midi 2.0.28 2fad0f62aa9a95ab0b5f151a6dcf03408f8d5442
fetch midi-file 1.2.4 e5803a8fc79cdd1692ac6ef6b1491043b397eb87
fetch array-flatten 3.0.0 6428ca2ee52c7b823192ec600fa3ed2f157cd541
fetch dxf-parser 1.1.2 0b3ba561cd84b5945bee17403e235599bee8c50b
fetch loglevel 1.9.2 c2e028d6c757720107df4e64508530db6621ba08
# SheetJS publishes its current releases only on its own site.
fetch xlsx 0.20.3 992725af0bb69fa9733590fcb8ab4a57e10b929b https://cdn.sheetjs.com/xlsx-0.20.3/xlsx-0.20.3.tgz

# Start clean: chunk names carry a hash of their contents.
rm -rf "$web"/viewer.js "$web"/chunk-*.js "$web"/draco "$web"/basis "$web"/archive "$web"/occt
(cd "$repo" && NODE_PATH="$work/node_modules" go run github.com/evanw/esbuild/cmd/esbuild@v0.28.2 \
	"$src/main.js" --bundle --minify --format=esm --splitting --target=safari16 \
	--legal-comments=none --outdir="$web" --entry-names=viewer --chunk-names=chunk-[name]-[hash] \
	"--alias:jszip=$work/node_modules/jszip/dist/jszip.min.js")

libs="$work/node_modules/three/examples/jsm/libs"
mkdir -p "$web/draco" "$web/basis" "$web/archive" "$web/occt"
# The full decoder: the glTF one cannot read a .drc point cloud.
cp "$libs/draco/draco_decoder.js" "$libs/draco/draco_decoder.wasm" "$libs/draco/draco_wasm_wrapper.js" "$web/draco/"
cp "$libs/basis/basis_transcoder.js" "$libs/basis/basis_transcoder.wasm" "$web/basis/"
cp "$work/node_modules/libarchive.js/dist/worker-bundle.js" "$work/node_modules/libarchive.js/dist/libarchive.wasm" "$web/archive/"
cp "$work/node_modules/occt-import-js/dist/occt-import-js.js" "$work/node_modules/occt-import-js/dist/occt-import-js.wasm" "$web/occt/"

{
	echo "Third-party code in this directory."
	for name in three ag-psd base64-js pako fzstd fflate libarchive.js docx-preview jszip hyparquet hyparquet-compressors hysnappy @tonejs/midi midi-file array-flatten dxf-parser loglevel xlsx; do
		printf '\n==== %s ====\n\n' "$name"
		cat "$work/node_modules/$name"/LICENSE* 2>/dev/null || grep '"license"' "$work/node_modules/$name/package.json"
	done
	for name in occt-import-js occt; do
		printf '\n==== %s ====\n\n' "$name"
		cat "$work/node_modules/occt-import-js/dist/license.$name.txt"
	done
	printf '\nocct-import-js and OpenCascade are LGPL 2.1; they ship as separate, replaceable files in occt/.\n'
	printf '\nThe archive reader also contains libarchive (BSD), zlib, bzip2 and liblzma.\n'
	printf '\n==== Draco decoder, Basis Universal transcoder ====\n\nApache License 2.0, Copyright Google LLC and Binomial LLC.\nhttps://www.apache.org/licenses/LICENSE-2.0\n'
} >"$web/THIRD_PARTY_LICENSES.txt"
# The large decoders are embedded compressed; the host unpacks them.
gzip -9nf "$web"/draco/*.wasm "$web"/basis/*.wasm "$web"/archive/*.wasm "$web"/occt/*.wasm
du -sh "$web"
