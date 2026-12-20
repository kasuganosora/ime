#include "engine.h"

#include <signal.h>
#include <stdlib.h>

static IBusBus *bus = NULL;

static void on_disconnected(IBusBus *unused, gpointer user_data) {
    (void)unused;
    (void)user_data;
    ibus_quit();
}

static void on_signal(int sig) {
    (void)sig;
    ibus_quit();
}

/* The default factory does not request context IDs. Without them a dummy
 * desktop focus and a real text field both arrive as a bare FocusIn. */
static IBusEngine *create_engine(IBusFactory *factory, const gchar *name, gpointer unused) {
    (void)unused;
    if (g_strcmp0(name, "sora") != 0) {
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
    if (!ibus_imecore_engine_setup()) {
        return 1;
    }

    bus = ibus_bus_new();
    g_object_ref_sink(bus);
    if (!ibus_bus_is_connected(bus)) {
        g_printerr("imecore: not connected to ibus\n");
        ibus_imecore_engine_teardown();
        return 1;
    }
    g_signal_connect(bus, "disconnected", G_CALLBACK(on_disconnected), NULL);

    IBusFactory *factory = ibus_factory_new(ibus_bus_get_connection(bus));
    g_object_ref_sink(factory);
    g_signal_connect(factory, "create-engine", G_CALLBACK(create_engine), NULL);
    if (!ibus_bus_request_name(bus, "org.imecore.IBus", 0)) {
        g_printerr("imecore: failed to request bus name\n");
        ibus_imecore_engine_teardown();
        return 1;
    }

    signal(SIGTERM, on_signal);
    signal(SIGINT, on_signal);
    ibus_main();

    ibus_imecore_engine_teardown();
    g_object_unref(factory);
    g_object_unref(bus);
    return 0;
}
