#!/bin/sh
set -e
if [ "$1" = "configure" ]; then
    status=0
    /usr/bin/gmux 'server' 'shield' '--system' || status=$?
    if [ "$status" -ne 0 ]; then
        printf '%s failed with exit status %s; dpkg goes on\n' 'gmux postinst: /usr/bin/gmux server shield --system' "$status" >&2
    fi
fi
