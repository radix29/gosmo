#!/usr/bin/env bash
# Builds the SQL projects here into ../packages/projects with Microsoft.Build.Sql,
# on a host with the .NET SDK reached over ssh (Windows, cmd as its shell).
#   dac/testdata/projects/build.sh [host]
set -euo pipefail
host=${1:?usage: build.sh <ssh host with the .NET SDK>}
here=$(cd "$(dirname "$0")" && pwd)
# Not the home directory: a project reference records its path in model.xml.
dir='C:\gosmo_dac_projects'
ssh "$host" "(if exist $dir rd /s /q $dir) & mkdir $dir" >/dev/null
tar -C "$here" -cf - shop app | ssh "$host" "tar -xf - -C $dir"
ssh "$host" "cd $dir && dotnet build app -c Release --nologo"
mkdir -p "$here/../packages/projects"
for p in shop app; do
	ssh "$host" "cd $dir && tar -cf - -C $p/bin/Release $p.dacpac" | tar -xf - -C "$here/../packages/projects"
done
ssh "$host" "rd /s /q $dir"
