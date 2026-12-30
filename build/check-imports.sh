#!/usr/bin/env bash
# SPDX-License-Identifier: BSD-2-Clause
# SPDX-FileCopyrightText: 2026 Aryan Ameri <github@aryan.ameri.coffee>

# check-imports INITDB: check that INITDB imports popen and system from the
# C library, the two calls divbast-initdb.so stands in for. An initdb that
# starts its programs in some other way would pass the library by, and need
# the shell the image does not have. Prints one ERROR line on stderr for
# each of the two it does not import, and then exits 1.
set -euo pipefail

if [[ $# -ne 1 ]]; then
	echo "ERROR: usage: check-imports INITDB" >&2
	exit 2
fi
# The names are read whole before grep looks: grep -q stops at the first
# match, and under pipefail the writer it leaves would fail the check
imports=$(readelf --dyn-syms -W "$1" | awk '$7 == "UND" { sub(/@.*/, "", $8); print $8 }')
faults=0
for name in popen system; do
	if ! grep -qx "${name}" <<<"${imports}"; then
		echo "ERROR: $1 does not import ${name}, so divbast-initdb.so may no longer stand in for the shell: see how this initdb starts its programs, and change the library to match" >&2
		faults=$((faults + 1))
	fi
done
if [[ ${faults} -gt 0 ]]; then
	exit 1
fi
echo "$1 imports popen and system, which divbast-initdb.so stands in for"
