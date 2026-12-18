#!/bin/sh
set -e
if [ "$1" = "remove" ]; then
    status=0
    /usr/bin/gmux 'server' 'shield' '--remove' || status=$?
    if [ "$status" -ne 0 ]; then
        printf '%s failed with exit status %s; dpkg goes on\n' 'gmux prerm: /usr/bin/gmux server shield --remove' "$status" >&2
    fi
fi
