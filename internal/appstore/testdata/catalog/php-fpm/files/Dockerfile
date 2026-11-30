ARG VERSION
FROM php:${VERSION}-fpm
COPY --from=ghcr.io/mlocati/php-extension-installer:2.11 /usr/bin/install-php-extensions /usr/local/bin/
ARG PHP_EXTENSIONS
RUN set -eu; \
    set -f; \
    for extension in $PHP_EXTENSIONS; do \
        case "$extension" in ''|*[!a-zA-Z0-9_]*) exit 2 ;; esac; \
    done; \
    if [ -n "$PHP_EXTENSIONS" ]; then install-php-extensions $PHP_EXTENSIONS; fi
