#!/bin/sh
set -eu

stage=$1
licenses=$stage/licenses
manifest=scripts/release-notices.txt

# The union of all target graphs must match the reviewed module versions.
sed '/^$/d' "$stage/module-list" | sort -u > "$stage/modules"
cut -d ' ' -f 1,2 "$stage/modules" > "$stage/actual-modules"
cut -d ' ' -f 1,2 "$manifest" > "$stage/expected-modules"
diff -u "$stage/expected-modules" "$stage/actual-modules"

while IFS=' ' read -r module _ root; do
    names=$(awk -v module="$module" '$1 == module { for (i = 3; i <= NF; i++) print $i }' "$manifest")
    for name in $names; do
        dest=$licenses/$module/$name
        mkdir -p "${dest%/*}"
        cp "$root/$name" "$dest"
    done
done < "$stage/modules"

goroot=$(go env GOROOT)
mkdir -p "$licenses/go"
cp "$goroot/LICENSE" "$goroot/PATENTS" scripts/go-release-notices.txt "$licenses/go/"
for module in "$goroot"/src/vendor/golang.org/x/*; do
    dest=$licenses/go/vendor/golang.org/x/${module##*/}
    mkdir -p "$dest"
    cp "$module/LICENSE" "$module/PATENTS" "$dest/"
done

cp "$stage/actual-modules" "$licenses/modules.txt"
cp LICENSE THIRD_PARTY_NOTICES.md "$stage/"
