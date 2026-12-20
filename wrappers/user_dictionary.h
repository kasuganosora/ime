#ifndef IMECORE_WRAPPERS_USER_DICTIONARY_H
#define IMECORE_WRAPPERS_USER_DICTIONARY_H

#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include "imecore.h"

/* Shared setup for the Linux frontends. A second process can use a snapshot
 * without overwriting selections made by the process holding the file lock. */
static inline void open_desktop_user_dictionary(ime_engine_t engine, const char *path) {
    const char *capacity = getenv("IMECORE_USER_CAPACITY");
    if (capacity && *capacity) {
        char *end = NULL;
        long long n = strtoll(capacity, &end, 10);
        if (*end || n < 1 || n > INT32_MAX || ime_engine_set_user_capacity(engine, (int32_t)n) != IME_OK) {
            fprintf(stderr, "imecore: ignoring invalid IMECORE_USER_CAPACITY\n");
        }
    }
    if (path && *path && ime_engine_open_user_dict(engine, path, 30) != IME_OK) {
        char message[256] = {0};
        ime_last_error(message, sizeof(message));
        fprintf(stderr, "imecore: autosave disabled: %s\n", message);
        ime_engine_load_user_dict(engine, path, NULL);
    }
}
#endif
