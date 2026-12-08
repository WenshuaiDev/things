#!/bin/sh
# Runs in the Linux volume. Publish the entire legacy tree only after a complete copy.
set -eu
exec 9</files
flock -x 9
if [ -d /files/objects ]; then exit 0; fi

# A previous interrupted import may have left an unpublished copy.
rm -rf /files/importing
mkdir -m 700 /files/importing
cp -a /legacy/. /files/importing/
chown -R "$1:$2" /files/importing
chmod 700 /files/importing
mv /files/importing /files/objects
