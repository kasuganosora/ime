#include "engine.h"

#include <glib-unix.h>
#include <stdlib.h>

static IBusBus *bus = NULL;

static void on_disconnected(IBusBus *unused, gpointer user_data) {
    (void)unused;
    (void)user_data;
    ibus_quit();
}

static gboolean on_unix_signal(gpointer user_data) {
    guint *source_id = (guint *)user_data;
    if (source_id != NULL) {
        *source_id = 0;
    }
    ibus_quit();
    return G_SOURCE_REMOVE;
}

/* The default factory does not request context IDs. Without them a dummy
 * desktop focus and a real text field both arrive as a bare FocusIn. */
static IBusEngine *create_engine(IBusFactory *factory, const gchar *name, gpointer unused) {
    (void)unused;
    if (g_strcmp0(name, "sora") != 0 && g_strcmp0(name, "sora-ja") != 0) {
        return NULL;
    }
    static guint next_id;
    gchar *path = g_strdup_printf("/org/freedesktop/IBus/Engine/%u", ++next_id);
    IBusEngine *engine = g_object_new(IBUS_TYPE_IMECORE_ENGINE,
                                      "engine-name", name,
                                      "object-path", path,
                                      "connection", ibus_service_get_connection(IBUS_SERVICE(factory)),
                                      "has-focus-id", TRUE,
                                      NULL);
    g_free(path);
    return engine;
}

int main(int argc, char **argv) {
    (void)argc;
    (void)argv;

    ibus_init();

    /* ibus_bus_new() returns a non-floating singleton with an owned reference. */
    bus = ibus_bus_new();
    if (!ibus_bus_is_connected(bus)) {
        g_printerr("imecore: not connected to ibus\n");
        g_object_unref(bus);
        return 1;
    }
    g_signal_connect(bus, "disconnected", G_CALLBACK(on_disconnected), NULL);

    IBusFactory *factory = ibus_factory_new(ibus_bus_get_connection(bus));
    g_object_ref_sink(factory);
    g_signal_connect(factory, "create-engine", G_CALLBACK(create_engine), NULL);

    guint name_flags = IBUS_BUS_NAME_FLAG_REPLACE_EXISTING | IBUS_BUS_NAME_FLAG_ALLOW_REPLACEMENT;
    if (!ibus_bus_request_name(bus, "org.imecore.IBus", name_flags)) {
        g_printerr("imecore: failed to request bus name\n");
        ibus_object_destroy(IBUS_OBJECT(factory));
        g_object_unref(factory);
        g_object_unref(bus);
        return 1;
    }

    if (!ibus_imecore_engine_setup()) {
        ibus_object_destroy(IBUS_OBJECT(factory));
        g_object_unref(factory);
        g_object_unref(bus);
        return 1;
    }

    guint sigterm_id = 0;
    guint sigint_id = 0;
    sigterm_id = g_unix_signal_add(SIGTERM, on_unix_signal, &sigterm_id);
    sigint_id = g_unix_signal_add(SIGINT, on_unix_signal, &sigint_id);
    ibus_main();

    if (sigterm_id > 0) {
        g_source_remove(sigterm_id);
    }
    if (sigint_id > 0) {
        g_source_remove(sigint_id);
    }
    ibus_object_destroy(IBUS_OBJECT(factory));
    g_object_unref(factory);
    ibus_imecore_engine_teardown();
    g_object_unref(bus);
    return 0;
}
