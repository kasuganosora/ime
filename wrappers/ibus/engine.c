#include "engine.h"

#include <gio/gio.h>
#include <glib.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/stat.h>

#include "imecore.h"
#include "../user_dictionary.h"

#define SHIFT_TAP_TIMEOUT_US (800 * (gint64)1000)

typedef struct _IBusImecoreEngine IBusImecoreEngine;
typedef struct _IBusImecoreEngineClass IBusImecoreEngineClass;

typedef enum {
    FOCUS_NONE,
    FOCUS_CHECKING,
    FOCUS_KEY_ONLY,
    FOCUS_TEXT
} FocusState;

typedef struct {
    gboolean initialized;
    gboolean exists;
    guint64 dev;
    guint64 ino;
    gint64 mtime_sec;
    gint64 mtime_nsec;
    gint64 size;
} PrefStamp;

struct _IBusImecoreEngine {
    IBusEngine parent;
    ime_language_t language;
    ime_session_t session;
    gchar *preceding;
    gchar *client;
    guint purpose;
    guint hints;
    FocusState focus;
    gchar *context_path;
    guint focus_serial;
    guint pending_shift;
    gint64 pending_shift_us;
    guint64 pref_gen;
    gboolean ja_passthrough;
    gboolean ui_visible;
    guint64 ui_generation;
    guint ui_candidate_count;

    IBusPropList *prop_list;
    IBusProperty *prop_input_mode;
    IBusProperty *prop_trad;
    IBusProperty *prop_punct;
    IBusProperty *prop_width;
    IBusProperty *prop_setup;
    gboolean props_registered;
};

struct _IBusImecoreEngineClass {
    IBusEngineClass parent;
};

G_DEFINE_TYPE(IBusImecoreEngine, ibus_imecore_engine, IBUS_TYPE_ENGINE)

static ime_engine_t g_engine = IME_INVALID_HANDLE;
static gboolean g_direct = FALSE;
static gboolean g_options_loaded = FALSE;
static ime_desktop_options_t options = {0, 0, 0, 1, 1};
static gboolean g_ja_direct = FALSE;
static gboolean g_ja_options_loaded = FALSE;
static ime_desktop_options_t g_ja_options = {0, 0, 0, 1, 1};
static GPtrArray *g_instances = NULL;

#define SYNC_LOAD_BUDGET_US (35 * G_TIME_SPAN_MILLISECOND)

static GMutex g_load_mu;
static GCond g_load_cond;
static GThread *g_load_thread = NULL;
static gboolean g_load_finished = FALSE;
static gboolean g_setup_waiting = FALSE;
static gboolean g_shutting_down = FALSE;
static ime_engine_t g_loaded_pending = IME_INVALID_HANDLE;
static guint g_publish_idle_id = 0;

typedef enum {
    JA_UNLOADED,
    JA_LOADING,
    JA_READY,
    JA_FAILED,
    JA_CLOSED
} JaLoadState;

static JaLoadState g_ja_state = JA_UNLOADED;
static GMutex g_ja_mu;
static GThread *g_ja_load_thread = NULL;
static gboolean g_ja_load_finished = FALSE;
static gboolean g_ja_shutting_down = FALSE;
static guint g_ja_publish_idle_id = 0;
static gchar *g_ja_error = NULL;

static GFileMonitor *g_pref_monitor = NULL;
static PrefStamp g_pref_stamp = {0};
static guint64 g_pref_gen = 1;

static GFileMonitor *g_custom_dict_monitor = NULL;
static PrefStamp g_custom_dict_stamp = {0};

static void hide_ui(IBusEngine *engine);
static void update_ui(IBusImecoreEngine *engine);
static void refresh_context(IBusImecoreEngine *engine);
static void sync_properties(IBusImecoreEngine *engine, gboolean emit_update);
static void register_properties(IBusImecoreEngine *engine);
static void maybe_reload_preferences(IBusImecoreEngine *active, gboolean force);
static void maybe_reload_custom_dict(gboolean force);
static gboolean session_actively_editing(IBusImecoreEngine *engine);
static gboolean ja_ready(void);
static gboolean language_ready(ime_language_t language);
static gboolean ensure_session(IBusImecoreEngine *engine);
static void ensure_ja_load_started(gboolean retry_failed);
static gboolean publish_ja_loaded_idle(gpointer unused);
static void publish_ja_loaded_result(void);

static gboolean data_dir_ready(const gchar *dir) {
    if (dir == NULL || dir[0] == '\0') {
        return FALSE;
    }
    gchar *dict = g_build_filename(dir, "imecore_dict.bin", NULL);
    gboolean ready = g_file_test(dict, G_FILE_TEST_IS_REGULAR);
    g_free(dict);
    return ready;
}

static gchar *default_data_dir(void) {
    const gchar *override = g_getenv("IMECORE_DATA_DIR");
    if (override != NULL && override[0] != '\0') {
        return g_strdup(override);
    }

    const gchar *system_dirs[] = {"/usr/share/imecore", "/usr/local/share/imecore", NULL};
    for (int i = 0; system_dirs[i] != NULL; i++) {
        if (data_dir_ready(system_dirs[i])) {
            return g_strdup(system_dirs[i]);
        }
    }

    const gchar *xdg = g_getenv("XDG_DATA_HOME");
    gchar *user_dir = NULL;
    if (xdg != NULL && xdg[0] != '\0') {
        user_dir = g_build_filename(xdg, "imecore", NULL);
    } else {
        const gchar *home = g_get_home_dir();
        if (home != NULL && home[0] != '\0') {
            user_dir = g_build_filename(home, ".local", "share", "imecore", NULL);
        }
    }
    if (user_dir != NULL && data_dir_ready(user_dir)) {
        return user_dir;
    }
    g_free(user_dir);
    return g_strdup("/usr/share/imecore");
}

static gboolean ja_data_dir_ready(const gchar *dir) {
    if (dir == NULL || dir[0] == '\0') {
        return FALSE;
    }
    gchar *manifest = g_build_filename(dir, "manifest.json", NULL);
    gboolean ready = g_file_test(manifest, G_FILE_TEST_IS_REGULAR);
    g_free(manifest);
    return ready;
}

static gchar *ja_data_dir_pick(const gchar *dir) {
    if (dir == NULL || dir[0] == '\0') {
        return NULL;
    }
    gchar *active = g_build_filename(dir, "current", NULL);
    if (ja_data_dir_ready(active)) {
        return active;
    }
    g_free(active);
    if (ja_data_dir_ready(dir)) {
        return g_strdup(dir);
    }
    return NULL;
}

static gchar *resolve_ja_data_dir(void) {
    const gchar *override = g_getenv("SORA_JA_DATA_DIR");
    if (override != NULL && override[0] != '\0') {
        return g_strdup(override);
    }
    const gchar *system_dirs[] = {"/usr/share/imecore/ja",
                                  "/usr/local/share/imecore/ja",
                                  NULL};
    for (int i = 0; system_dirs[i] != NULL; i++) {
        gchar *found = ja_data_dir_pick(system_dirs[i]);
        if (found != NULL) {
            return found;
        }
    }
    const gchar *xdg = g_getenv("XDG_DATA_HOME");
    gchar *user_dir = NULL;
    if (xdg != NULL && xdg[0] != '\0') {
        user_dir = g_build_filename(xdg, "imecore", "ja", NULL);
    } else {
        const gchar *home = g_get_home_dir();
        if (home != NULL && home[0] != '\0') {
            user_dir = g_build_filename(home, ".local", "share", "imecore", "ja", NULL);
        }
    }
    if (user_dir != NULL) {
        gchar *found = ja_data_dir_pick(user_dir);
        if (found != NULL) {
            g_free(user_dir);
            return found;
        }
    }
    g_free(user_dir);
    return g_strdup("/usr/share/imecore/ja/current");
}

static gchar *default_user_dict_path(void) {
    const gchar *override = g_getenv("IMECORE_USER_DICT");
    if (override != NULL && override[0] != '\0') {
        return g_strdup(override);
    }
    const gchar *xdg = g_getenv("XDG_DATA_HOME");
    if (xdg != NULL && xdg[0] != '\0') {
        return g_build_filename(xdg, "imecore", "user.dict", NULL);
    }
    const gchar *home = g_get_home_dir();
    if (home != NULL && home[0] != '\0') {
        return g_build_filename(home, ".local", "share", "imecore", "user.dict", NULL);
    }
    return NULL;
}

static gchar *preferences_file_path(void) {
    const gchar *xdg = g_getenv("XDG_CONFIG_HOME");
    if (xdg != NULL && xdg[0] != '\0') {
        return g_build_filename(xdg, "imecore", "preferences.json", NULL);
    }
    const gchar *home = g_get_home_dir();
    if (home != NULL && home[0] != '\0') {
        return g_build_filename(home, ".config", "imecore", "preferences.json", NULL);
    }
    return g_build_filename(g_get_user_config_dir(), "imecore", "preferences.json", NULL);
}

static gchar *custom_dict_file_path(void) {
    const gchar *xdg = g_getenv("XDG_CONFIG_HOME");
    if (xdg != NULL && xdg[0] != '\0') {
        return g_build_filename(xdg, "imecore", "custom.dict.yaml", NULL);
    }
    const gchar *home = g_get_home_dir();
    if (home != NULL && home[0] != '\0') {
        return g_build_filename(home, ".config", "imecore", "custom.dict.yaml", NULL);
    }
    return g_build_filename(g_get_user_config_dir(), "imecore", "custom.dict.yaml", NULL);
}

static const gchar *resolve_icon_path(void) {
#ifdef SORA_ICON_PATH
    if (g_file_test(SORA_ICON_PATH, G_FILE_TEST_IS_REGULAR)) {
        return SORA_ICON_PATH;
    }
#endif
#ifdef SORA_BUILD_ICON_PATH
    if (g_file_test(SORA_BUILD_ICON_PATH, G_FILE_TEST_IS_REGULAR)) {
        return SORA_BUILD_ICON_PATH;
    }
#endif
    return "preferences-desktop-keyboard";
}

static const gchar *resolve_preferences_exec(void) {
    const gchar *env_exec = g_getenv("SORA_PREFERENCES_EXEC");
    if (env_exec != NULL && env_exec[0] != '\0') {
        return env_exec;
    }
#ifdef SORA_PREFERENCES_EXEC
    if (g_file_test(SORA_PREFERENCES_EXEC, G_FILE_TEST_IS_EXECUTABLE)) {
        return SORA_PREFERENCES_EXEC;
    }
#endif
#ifdef SORA_BUILD_PREFERENCES_EXEC
    if (g_file_test(SORA_BUILD_PREFERENCES_EXEC, G_FILE_TEST_IS_EXECUTABLE)) {
        return SORA_BUILD_PREFERENCES_EXEC;
    }
#endif
    return "sora-preferences";
}

static void launch_preferences(void) {
    const gchar *exec_path = resolve_preferences_exec();
    gchar *argv[] = {(gchar *)exec_path, NULL};
    GError *err = NULL;
    if (!g_spawn_async(NULL, argv, NULL, G_SPAWN_SEARCH_PATH, NULL, NULL, NULL, &err)) {
        g_printerr("imecore: failed to launch preferences (%s): %s\n",
                   exec_path, err != NULL ? err->message : "unknown error");
        g_clear_error(&err);
    }
}

static gboolean dict_ready(void) {
    return g_engine != IME_INVALID_HANDLE;
}

static JaLoadState ja_state_get(void) {
    g_mutex_lock(&g_ja_mu);
    JaLoadState state = g_ja_state;
    g_mutex_unlock(&g_ja_mu);
    return state;
}

static gboolean ja_ready(void) {
    return g_engine != IME_INVALID_HANDLE && ja_state_get() == JA_READY;
}

static gboolean language_ready(ime_language_t language) {
    return language == IME_LANGUAGE_JA ? ja_ready() : dict_ready();
}

static gboolean bypass_purpose(IBusImecoreEngine *engine) {
    switch (engine->purpose) {
    case IBUS_INPUT_PURPOSE_PASSWORD:
    case IBUS_INPUT_PURPOSE_PIN:
    case IBUS_INPUT_PURPOSE_DIGITS:
    case IBUS_INPUT_PURPOSE_NUMBER:
    case IBUS_INPUT_PURPOSE_PHONE:
    case IBUS_INPUT_PURPOSE_EMAIL:
        return TRUE;
    default:
        return FALSE;
    }
}

static gboolean language_direct(ime_language_t language) {
    return language == IME_LANGUAGE_JA ? g_ja_direct : g_direct;
}

static void set_language_direct(ime_language_t language, gboolean direct) {
    if (language == IME_LANGUAGE_JA) {
        g_ja_direct = direct;
    } else {
        g_direct = direct;
    }
}

static const ime_desktop_options_t *language_options(ime_language_t language) {
    return language == IME_LANGUAGE_JA ? &g_ja_options : &options;
}

static gboolean direct_input(IBusImecoreEngine *engine) {
    return language_direct(engine->language) || bypass_purpose(engine);
}

static gboolean text_input_focused(IBusImecoreEngine *engine) {
    return engine->focus == FOCUS_TEXT;
}

static void clear_pending_shift(IBusImecoreEngine *engine) {
    engine->pending_shift = 0;
    engine->pending_shift_us = 0;
}

static void enter_direct(IBusImecoreEngine *engine) {
    if (engine->session != IME_INVALID_HANDLE) {
        ime_session_reset(engine->session);
    }
    engine->ja_passthrough = FALSE;
    hide_ui(IBUS_ENGINE(engine));
}

static void read_file_stamp(const gchar *path, PrefStamp *out) {
    memset(out, 0, sizeof(*out));
    out->initialized = TRUE;
    struct stat st;
    if (path != NULL && stat(path, &st) == 0) {
        out->exists = TRUE;
        out->dev = (guint64)st.st_dev;
        out->ino = (guint64)st.st_ino;
        out->mtime_sec = (gint64)st.st_mtim.tv_sec;
        out->mtime_nsec = (gint64)st.st_mtim.tv_nsec;
        out->size = (gint64)st.st_size;
    }
}

static void read_pref_stamp(PrefStamp *out) {
    gchar *path = preferences_file_path();
    read_file_stamp(path, out);
    g_free(path);
}

static void read_custom_dict_stamp(PrefStamp *out) {
    gchar *path = custom_dict_file_path();
    read_file_stamp(path, out);
    g_free(path);
}

static gboolean pref_stamp_equal(const PrefStamp *a, const PrefStamp *b) {
    if (!a->initialized || !b->initialized || a->exists != b->exists) {
        return FALSE;
    }
    if (!a->exists) {
        return TRUE;
    }
    return a->dev == b->dev &&
           a->ino == b->ino &&
           a->mtime_sec == b->mtime_sec &&
           a->mtime_nsec == b->mtime_nsec &&
           a->size == b->size;
}

static void apply_preferences_to_instance(IBusImecoreEngine *inst, gboolean update_global_mode) {
    if (inst->session == IME_INVALID_HANDLE) {
        return;
    }
    ime_desktop_options_t next;
    if (ime_session_load_preferences(inst->session, &next) == IME_OK) {
        if (update_global_mode) {
            if (inst->language == IME_LANGUAGE_JA) {
                if (!g_ja_options_loaded || next.english != g_ja_options.english ||
                    (!next.shift_switch && !next.ctrl_space_switch)) {
                    g_ja_direct = next.english != 0;
                }
                g_ja_options = next;
                g_ja_options_loaded = TRUE;
            } else {
                if (!g_options_loaded || next.english != options.english ||
                    (!next.shift_switch && !next.ctrl_space_switch)) {
                    g_direct = next.english != 0;
                }
                options = next;
                g_options_loaded = TRUE;
            }
        }
        inst->pref_gen = g_pref_gen;
    }
}

static gboolean ensure_session(IBusImecoreEngine *engine) {
    if (engine == NULL) {
        return FALSE;
    }
    if (engine->session != IME_INVALID_HANDLE) {
        return TRUE;
    }
    if (!language_ready(engine->language)) {
        return FALSE;
    }
    if (engine->language == IME_LANGUAGE_JA) {
        engine->session = ime_session_new_language(g_engine, IME_LANGUAGE_JA);
    } else {
        engine->session = ime_session_new(g_engine);
    }
    if (engine->session == IME_INVALID_HANDLE) {
        return FALSE;
    }
    ime_session_set_private(engine->session,
                            (engine->hints & IBUS_INPUT_HINT_PRIVATE) != 0);
    apply_preferences_to_instance(engine, TRUE);
    return TRUE;
}

static void maybe_reload_preferences(IBusImecoreEngine *active, gboolean force) {
    if (!dict_ready()) {
        return;
    }
    PrefStamp cur;
    read_pref_stamp(&cur);
    gboolean file_changed = force || !pref_stamp_equal(&g_pref_stamp, &cur);
    if (file_changed) {
        g_pref_stamp = cur;
        g_pref_gen++;
        gboolean updated_zh = FALSE;
        gboolean updated_ja = FALSE;
        if (g_instances != NULL) {
            for (guint i = 0; i < g_instances->len; i++) {
                IBusImecoreEngine *inst = g_ptr_array_index(g_instances, i);
                if (inst->session != IME_INVALID_HANDLE) {
                    gboolean *updated =
                        inst->language == IME_LANGUAGE_JA ? &updated_ja : &updated_zh;
                    apply_preferences_to_instance(inst, !*updated);
                    *updated = TRUE;
                }
                if (direct_input(inst)) {
                    enter_direct(inst);
                } else if (text_input_focused(inst)) {
                    update_ui(inst);
                }
                sync_properties(inst, text_input_focused(inst));
            }
        }
        return;
    }
    if (active != NULL && active->session != IME_INVALID_HANDLE && active->pref_gen != g_pref_gen) {
        gboolean loaded = active->language == IME_LANGUAGE_JA
                              ? g_ja_options_loaded
                              : g_options_loaded;
        apply_preferences_to_instance(active, !loaded);
        sync_properties(active, TRUE);
    }
}

static void maybe_reload_custom_dict(gboolean force) {
    if (!dict_ready()) {
        return;
    }
    PrefStamp cur;
    read_custom_dict_stamp(&cur);
    if (!force && pref_stamp_equal(&g_custom_dict_stamp, &cur)) {
        return;
    }
    g_custom_dict_stamp = cur;
    ime_engine_reload_custom_dict(g_engine, NULL);
    if (g_instances != NULL) {
        for (guint i = 0; i < g_instances->len; i++) {
            IBusImecoreEngine *inst = g_ptr_array_index(g_instances, i);
            if (inst->language != IME_LANGUAGE_ZH_HANS) {
                continue;
            }
            if (inst->session == IME_INVALID_HANDLE || !text_input_focused(inst) || direct_input(inst)) {
                continue;
            }
            ime_session_state_t st;
            memset(&st, 0, sizeof(st));
            if (ime_session_get_state(inst->session, &st) == IME_OK) {
                if (st.composing && !st.associating &&
                    (st.committed_prefix == NULL || st.committed_prefix[0] == '\0') &&
                    st.raw_keys != NULL && st.raw_keys[0] != '\0') {
                    ime_session_set_input(inst->session, st.raw_keys);
                    update_ui(inst);
                }
                ime_free_session_state(&st);
            }
        }
    }
}

static void sync_instance_preferences_if_needed(IBusImecoreEngine *engine) {
    if (engine != NULL && !session_actively_editing(engine)) {
        maybe_reload_custom_dict(FALSE);
    }
    if (g_pref_monitor == NULL) {
        maybe_reload_preferences(engine, FALSE);
        return;
    }
    if (dict_ready() && engine != NULL && engine->session != IME_INVALID_HANDLE && engine->pref_gen != g_pref_gen) {
        gboolean loaded = engine->language == IME_LANGUAGE_JA
                              ? g_ja_options_loaded
                              : g_options_loaded;
        apply_preferences_to_instance(engine, !loaded);
        sync_properties(engine, TRUE);
    }
}

static void on_pref_file_changed(GFileMonitor *monitor,
                                 GFile *file,
                                 GFile *other_file,
                                 GFileMonitorEvent event_type,
                                 gpointer user_data) {
    (void)monitor;
    (void)file;
    (void)other_file;
    (void)user_data;
    switch (event_type) {
    case G_FILE_MONITOR_EVENT_CHANGED:
    case G_FILE_MONITOR_EVENT_CHANGES_DONE_HINT:
    case G_FILE_MONITOR_EVENT_CREATED:
    case G_FILE_MONITOR_EVENT_DELETED:
    case G_FILE_MONITOR_EVENT_MOVED_IN:
    case G_FILE_MONITOR_EVENT_MOVED_OUT:
    case G_FILE_MONITOR_EVENT_RENAMED:
        maybe_reload_preferences(NULL, TRUE);
        break;
    default:
        break;
    }
}

static void on_custom_dict_file_changed(GFileMonitor *monitor,
                                        GFile *file,
                                        GFile *other_file,
                                        GFileMonitorEvent event_type,
                                        gpointer user_data) {
    (void)monitor;
    (void)file;
    (void)other_file;
    (void)user_data;
    switch (event_type) {
    case G_FILE_MONITOR_EVENT_CHANGED:
    case G_FILE_MONITOR_EVENT_CHANGES_DONE_HINT:
    case G_FILE_MONITOR_EVENT_CREATED:
    case G_FILE_MONITOR_EVENT_DELETED:
    case G_FILE_MONITOR_EVENT_MOVED_IN:
    case G_FILE_MONITOR_EVENT_MOVED_OUT:
    case G_FILE_MONITOR_EVENT_RENAMED:
        maybe_reload_custom_dict(TRUE);
        break;
    default:
        break;
    }
}

static void mark_loader_finished_locked(void) {
    g_load_finished = TRUE;
    g_cond_broadcast(&g_load_cond);
}

static void take_and_publish_loaded_engine(void) {
    g_mutex_lock(&g_load_mu);
    ime_engine_t loaded = g_loaded_pending;
    g_loaded_pending = IME_INVALID_HANDLE;
    g_publish_idle_id = 0;
    gboolean shutting_down = g_shutting_down;
    GThread *done_thread = NULL;
    if (g_load_finished && g_load_thread != NULL) {
        done_thread = g_load_thread;
        g_load_thread = NULL;
    }
    g_mutex_unlock(&g_load_mu);

    if (done_thread != NULL) {
        g_thread_join(done_thread);
    }

    if (loaded == IME_INVALID_HANDLE) {
        return;
    }
    if (shutting_down) {
        ime_engine_free(loaded);
        return;
    }

    g_engine = loaded;
    read_custom_dict_stamp(&g_custom_dict_stamp);
    gboolean has_ja = FALSE;
    if (g_instances != NULL) {
        for (guint i = 0; i < g_instances->len; i++) {
            IBusImecoreEngine *inst = g_ptr_array_index(g_instances, i);
            if (inst->language == IME_LANGUAGE_JA) {
                has_ja = TRUE;
            }
            ensure_session(inst);
        }
    }
    if (has_ja) {
        ensure_ja_load_started(FALSE);
    }
    maybe_reload_preferences(NULL, TRUE);
    if (g_instances != NULL) {
        for (guint i = 0; i < g_instances->len; i++) {
            IBusImecoreEngine *inst = g_ptr_array_index(g_instances, i);
            if (inst->props_registered) {
                register_properties(inst);
            } else {
                sync_properties(inst, FALSE);
            }
            if (text_input_focused(inst) && !direct_input(inst)) {
                if (inst->language == IME_LANGUAGE_ZH_HANS) {
                    refresh_context(inst);
                }
                update_ui(inst);
            } else if (inst->language == IME_LANGUAGE_JA && text_input_focused(inst)) {
                update_ui(inst);
            }
        }
    }
}

static gboolean publish_loaded_engine_idle(gpointer unused) {
    (void)unused;
    take_and_publish_loaded_engine();
    return G_SOURCE_REMOVE;
}

static gpointer ja_load_thread(gpointer data) {
    gchar *dir = (gchar *)data;
    ime_status_t status = ime_engine_load_japanese(g_engine, dir != NULL ? dir : "");
    g_free(dir);
    char err[256] = {0};
    if (status != IME_OK) {
        ime_last_error(err, sizeof(err));
    }
    g_mutex_lock(&g_ja_mu);
    g_clear_pointer(&g_ja_error, g_free);
    if (g_ja_shutting_down) {
        g_ja_state = JA_CLOSED;
    } else if (status == IME_OK) {
        g_ja_state = JA_READY;
    } else {
        g_ja_state = JA_FAILED;
        g_ja_error = g_strdup(err[0] != '\0' ? err : "failed to load Japanese pack");
    }
    g_ja_load_finished = TRUE;
    if (g_ja_publish_idle_id == 0 && !g_ja_shutting_down) {
        g_ja_publish_idle_id = g_idle_add(publish_ja_loaded_idle, NULL);
    }
    g_mutex_unlock(&g_ja_mu);
    return NULL;
}

static void publish_ja_loaded_result(void) {
    if (g_instances == NULL) {
        return;
    }
    for (guint i = 0; i < g_instances->len; i++) {
        IBusImecoreEngine *inst = g_ptr_array_index(g_instances, i);
        if (inst->language != IME_LANGUAGE_JA) {
            continue;
        }
        ensure_session(inst);
        if (inst->props_registered) {
            register_properties(inst);
        } else {
            sync_properties(inst, FALSE);
        }
        if (text_input_focused(inst)) {
            update_ui(inst);
        }
    }
}

static gboolean publish_ja_loaded_idle(gpointer unused) {
    (void)unused;
    GThread *thread = NULL;
    gboolean shutting_down = FALSE;
    g_mutex_lock(&g_ja_mu);
    g_ja_publish_idle_id = 0;
    if (g_ja_load_finished && g_ja_load_thread != NULL) {
        thread = g_ja_load_thread;
        g_ja_load_thread = NULL;
        g_ja_load_finished = FALSE;
    }
    shutting_down = g_ja_shutting_down;
    g_mutex_unlock(&g_ja_mu);
    if (thread != NULL) {
        g_thread_join(thread);
    }
    if (!shutting_down) {
        publish_ja_loaded_result();
    }
    return G_SOURCE_REMOVE;
}

static void ensure_ja_load_started(gboolean retry_failed) {
    if (g_engine == IME_INVALID_HANDLE) {
        return;
    }
    GThread *previous = NULL;
    g_mutex_lock(&g_ja_mu);
    if (g_ja_state == JA_LOADING || g_ja_state == JA_READY ||
        g_ja_state == JA_CLOSED || g_ja_shutting_down) {
        g_mutex_unlock(&g_ja_mu);
        return;
    }
    if (g_ja_state == JA_FAILED && !retry_failed) {
        g_mutex_unlock(&g_ja_mu);
        return;
    }
    if (g_ja_load_thread != NULL && g_ja_load_finished) {
        previous = g_ja_load_thread;
        g_ja_load_thread = NULL;
        g_ja_load_finished = FALSE;
    }
    if (previous != NULL) {
        g_mutex_unlock(&g_ja_mu);
        g_thread_join(previous);
        g_mutex_lock(&g_ja_mu);
        if (g_ja_shutting_down) {
            g_mutex_unlock(&g_ja_mu);
            return;
        }
    }
    g_ja_state = JA_LOADING;
    g_clear_pointer(&g_ja_error, g_free);
    g_ja_load_finished = FALSE;
    gchar *dir = resolve_ja_data_dir();
    g_ja_load_thread = g_thread_new("imecore-ja-loader", ja_load_thread, dir);
    if (g_ja_load_thread == NULL) {
        g_free(dir);
        g_ja_state = JA_FAILED;
        g_ja_error = g_strdup("failed to start Japanese loader");
        if (g_ja_publish_idle_id == 0) {
            g_ja_publish_idle_id = g_idle_add(publish_ja_loaded_idle, NULL);
        }
    }
    g_mutex_unlock(&g_ja_mu);
}

static gpointer load_dicts_thread(gpointer unused) {
    (void)unused;
    ime_config_t cfg = ime_config_default();
    ime_engine_t eng = ime_engine_new(&cfg);
    if (eng == IME_INVALID_HANDLE) {
        g_printerr("imecore: failed to create engine\n");
        g_mutex_lock(&g_load_mu);
        mark_loader_finished_locked();
        g_mutex_unlock(&g_load_mu);
        return NULL;
    }

    gchar *data_dir = default_data_dir();
    int32_t count = 0;
    if (ime_engine_load_data_dir(eng, data_dir, &count) != IME_OK || count <= 0) {
        gchar buf[256] = {0};
        ime_last_error(buf, sizeof(buf));
        g_printerr("imecore: failed to load data dir %s: %s\n", data_dir, buf);
        g_free(data_dir);
        ime_engine_free(eng);
        g_mutex_lock(&g_load_mu);
        mark_loader_finished_locked();
        g_mutex_unlock(&g_load_mu);
        return NULL;
    }
    g_free(data_dir);

    g_mutex_lock(&g_load_mu);
    gboolean abort_now = g_shutting_down;
    if (abort_now) {
        mark_loader_finished_locked();
    }
    g_mutex_unlock(&g_load_mu);
    if (abort_now) {
        ime_engine_free(eng);
        return NULL;
    }

    gchar *path = default_user_dict_path();
    open_desktop_user_dictionary(eng, path);
    g_free(path);

    g_mutex_lock(&g_load_mu);
    if (g_shutting_down) {
        mark_loader_finished_locked();
        g_mutex_unlock(&g_load_mu);
        ime_engine_free(eng);
        return NULL;
    }
    g_loaded_pending = eng;
    if (!g_setup_waiting) {
        g_publish_idle_id = g_idle_add(publish_loaded_engine_idle, NULL);
    }
    mark_loader_finished_locked();
    g_mutex_unlock(&g_load_mu);
    return NULL;
}

gboolean ibus_imecore_engine_setup(void) {
    if (dict_ready() || g_load_thread != NULL) {
        return TRUE;
    }
    if (g_instances == NULL) {
        g_instances = g_ptr_array_new();
    }
    g_mutex_lock(&g_ja_mu);
    g_ja_shutting_down = FALSE;
    g_ja_state = JA_UNLOADED;
    g_ja_load_finished = FALSE;
    g_clear_pointer(&g_ja_error, g_free);
    g_mutex_unlock(&g_ja_mu);

    gchar *pref_path = preferences_file_path();
    if (pref_path != NULL) {
        gchar *pref_dir = g_path_get_dirname(pref_path);
        if (pref_dir != NULL) {
            g_mkdir_with_parents(pref_dir, 0700);
            g_free(pref_dir);
        }
        GFile *pref_file = g_file_new_for_path(pref_path);
        g_pref_monitor = g_file_monitor_file(pref_file, G_FILE_MONITOR_NONE, NULL, NULL);
        if (g_pref_monitor != NULL) {
            g_file_monitor_set_rate_limit(g_pref_monitor, 20);
            g_signal_connect(g_pref_monitor, "changed", G_CALLBACK(on_pref_file_changed), NULL);
        }
        g_object_unref(pref_file);
        g_free(pref_path);
    }

    gchar *custom_path = custom_dict_file_path();
    if (custom_path != NULL) {
        GFile *custom_file = g_file_new_for_path(custom_path);
        g_custom_dict_monitor = g_file_monitor_file(custom_file, G_FILE_MONITOR_NONE, NULL, NULL);
        if (g_custom_dict_monitor != NULL) {
            g_file_monitor_set_rate_limit(g_custom_dict_monitor, 20);
            g_signal_connect(g_custom_dict_monitor, "changed", G_CALLBACK(on_custom_dict_file_changed), NULL);
        }
        g_object_unref(custom_file);
        g_free(custom_path);
    }

    g_mutex_lock(&g_load_mu);
    g_shutting_down = FALSE;
    g_load_finished = FALSE;
    g_setup_waiting = TRUE;
    g_load_thread = g_thread_new("imecore-dict-loader", load_dicts_thread, NULL);
    if (g_load_thread == NULL) {
        g_setup_waiting = FALSE;
        g_mutex_unlock(&g_load_mu);
        return FALSE;
    }
    gint64 deadline = g_get_monotonic_time() + SYNC_LOAD_BUDGET_US;
    while (!g_load_finished) {
        if (!g_cond_wait_until(&g_load_cond, &g_load_mu, deadline)) {
            break;
        }
    }
    g_setup_waiting = FALSE;
    gboolean finished_now = g_load_finished;
    g_mutex_unlock(&g_load_mu);

    if (finished_now) {
        take_and_publish_loaded_engine();
    }
    return TRUE;
}

void ibus_imecore_engine_teardown(void) {
    g_mutex_lock(&g_ja_mu);
    g_ja_shutting_down = TRUE;
    if (g_ja_publish_idle_id != 0) {
        g_source_remove(g_ja_publish_idle_id);
        g_ja_publish_idle_id = 0;
    }
    GThread *ja_thread = g_ja_load_thread;
    g_ja_load_thread = NULL;
    g_mutex_unlock(&g_ja_mu);
    if (ja_thread != NULL) {
        g_thread_join(ja_thread);
    }
    g_mutex_lock(&g_ja_mu);
    g_ja_state = JA_CLOSED;
    g_clear_pointer(&g_ja_error, g_free);
    g_mutex_unlock(&g_ja_mu);

    g_mutex_lock(&g_load_mu);
    g_shutting_down = TRUE;
    if (g_publish_idle_id != 0) {
        g_source_remove(g_publish_idle_id);
        g_publish_idle_id = 0;
    }
    GThread *th = g_load_thread;
    g_load_thread = NULL;
    g_mutex_unlock(&g_load_mu);

    if (th != NULL) {
        g_thread_join(th);
    }

    g_mutex_lock(&g_load_mu);
    ime_engine_t pending = g_loaded_pending;
    g_loaded_pending = IME_INVALID_HANDLE;
    g_mutex_unlock(&g_load_mu);
    if (pending != IME_INVALID_HANDLE) {
        ime_engine_free(pending);
    }

    if (g_pref_monitor != NULL) {
        g_signal_handlers_disconnect_by_func(g_pref_monitor, (gpointer)(uintptr_t)on_pref_file_changed, NULL);
        g_file_monitor_cancel(g_pref_monitor);
        g_clear_object(&g_pref_monitor);
    }
    if (g_custom_dict_monitor != NULL) {
        g_signal_handlers_disconnect_by_func(g_custom_dict_monitor, (gpointer)(uintptr_t)on_custom_dict_file_changed, NULL);
        g_file_monitor_cancel(g_custom_dict_monitor);
        g_clear_object(&g_custom_dict_monitor);
    }

    if (g_instances != NULL) {
        for (guint i = 0; i < g_instances->len; i++) {
            IBusImecoreEngine *inst = g_ptr_array_index(g_instances, i);
            if (inst->session != IME_INVALID_HANDLE) {
                ime_session_free(inst->session);
                inst->session = IME_INVALID_HANDLE;
            }
        }
        g_ptr_array_free(g_instances, TRUE);
        g_instances = NULL;
    }

    if (dict_ready()) {
        if (ime_engine_free(g_engine) != IME_OK) {
            gchar buf[256] = {0};
            ime_last_error(buf, sizeof(buf));
            g_printerr("imecore: failed to save user dictionary: %s\n", buf);
        }
        g_engine = IME_INVALID_HANDLE;
    }
}

static void sync_single_prop(IBusImecoreEngine *engine,
                             IBusProperty *prop,
                             const gchar *label,
                             const gchar *symbol,
                             gboolean sensitive,
                             gboolean emit_update) {
    if (prop == NULL) {
        return;
    }
    const gchar *old_label = ibus_property_get_label(prop) ? ibus_text_get_text(ibus_property_get_label(prop)) : "";
    const gchar *old_sym = ibus_property_get_symbol(prop) ? ibus_text_get_text(ibus_property_get_symbol(prop)) : "";
    gboolean old_sens = ibus_property_get_sensitive(prop);
    if (g_strcmp0(old_label, label) == 0 &&
        g_strcmp0(old_sym, symbol) == 0 &&
        old_sens == sensitive) {
        return;
    }
    ibus_property_set_label(prop, ibus_text_new_from_string(label));
    ibus_property_set_symbol(prop, ibus_text_new_from_string(symbol));
    ibus_property_set_sensitive(prop, sensitive);
    if (emit_update && engine->props_registered) {
        ibus_engine_update_property(IBUS_ENGINE(engine), prop);
    }
}

static void sync_properties(IBusImecoreEngine *engine, gboolean emit_update) {
    if (engine == NULL || engine->prop_list == NULL) {
        return;
    }
    if (engine->language == IME_LANGUAGE_JA) {
        gboolean ready = ja_ready() && engine->session != IME_INVALID_HANDLE;
        gboolean locked_purpose = bypass_purpose(engine);
        gboolean direct = ready && direct_input(engine);
        int32_t fw = 0, ap = 0;
        if (ready) {
            ime_session_get_modes(engine->session, &fw, &ap, NULL);
        }
        const gchar *mode_label = "日本語モード";
        if (!ready) {
            mode_label = ja_state_get() == JA_FAILED
                             ? "日本語モード (辞書読込失敗)"
                             : "日本語モード (辞書読み込み中…)";
        } else if (direct) {
            mode_label = "英文モード";
        }
        sync_single_prop(engine, engine->prop_input_mode, mode_label,
                         direct ? "英" : "日",
                         ready ? (direct ? !locked_purpose : TRUE) : FALSE,
                         emit_update);
        sync_single_prop(engine, engine->prop_punct,
                         (ap || direct) ? "ASCII 句読点 (,.)" : "日本語句読点 (、。)",
                         (ap || direct) ? ",." : "、。",
                         ready && !direct, emit_update);
        sync_single_prop(engine, engine->prop_width,
                         fw ? "全角文字" : "半角文字",
                         fw ? "全" : "半",
                         ready && !direct, emit_update);
        return;
    }
    gboolean ready = dict_ready() && engine->session != IME_INVALID_HANDLE;
    gboolean locked_purpose = bypass_purpose(engine);
    gboolean direct = direct_input(engine);

    int32_t fw = 0, ap = 0, trad = 0;
    if (ready) {
        ime_session_get_modes(engine->session, &fw, &ap, &trad);
    }

    if (!ready) {
        sync_single_prop(engine, engine->prop_input_mode, "中文模式 (词库加载中…)", "中", FALSE, emit_update);
    } else if (direct) {
        sync_single_prop(engine, engine->prop_input_mode, "英文模式", "英", !locked_purpose, emit_update);
    } else {
        sync_single_prop(engine, engine->prop_input_mode, "中文模式", "中", TRUE, emit_update);
    }

    sync_single_prop(engine,
                     engine->prop_trad,
                     trad ? "繁體中文" : "简体中文",
                     trad ? "繁" : "简",
                     ready && !locked_purpose,
                     emit_update);

    sync_single_prop(engine,
                     engine->prop_punct,
                     (ap || direct) ? "英文标点 (,.)" : "中文标点 (，。)",
                     (ap || direct) ? ",." : "，。",
                     ready && !direct,
                     emit_update);

    sync_single_prop(engine,
                     engine->prop_width,
                     fw ? "全角字符" : "半角字符",
                     fw ? "全" : "半",
                     ready && !direct,
                     emit_update);
}

static void register_properties(IBusImecoreEngine *engine) {
    if (engine == NULL || engine->prop_list == NULL) {
        return;
    }
    sync_properties(engine, FALSE);
    ibus_engine_register_properties(IBUS_ENGINE(engine), engine->prop_list);
    engine->props_registered = TRUE;
}

static void init_properties(IBusImecoreEngine *engine) {
    gboolean ja = engine->language == IME_LANGUAGE_JA;
    engine->prop_list = ibus_prop_list_new();
    g_object_ref_sink(engine->prop_list);

    engine->prop_input_mode = ibus_property_new("InputMode",
                                                PROP_TYPE_NORMAL,
                                                ibus_text_new_from_static_string(ja ? "日本語モード" : "中文模式"),
                                                NULL,
                                                ibus_text_new_from_static_string(ja ? "日本語/英語の切替 (Shift / Ctrl+Space)" : "切换中英文 (Shift / Ctrl+Space)"),
                                                TRUE,
                                                TRUE,
                                                PROP_STATE_UNCHECKED,
                                                NULL);
    g_object_ref_sink(engine->prop_input_mode);
    ibus_property_set_symbol(engine->prop_input_mode, ibus_text_new_from_static_string(ja ? "日" : "中"));
    ibus_prop_list_append(engine->prop_list, engine->prop_input_mode);

    if (!ja) {
        engine->prop_trad = ibus_property_new("TradMode",
                                              PROP_TYPE_NORMAL,
                                              ibus_text_new_from_static_string("简体中文"),
                                              NULL,
                                              ibus_text_new_from_static_string("切换简繁体 (Ctrl+Shift+F)"),
                                              TRUE,
                                              TRUE,
                                              PROP_STATE_UNCHECKED,
                                              NULL);
        g_object_ref_sink(engine->prop_trad);
        ibus_property_set_symbol(engine->prop_trad, ibus_text_new_from_static_string("简"));
        ibus_prop_list_append(engine->prop_list, engine->prop_trad);
    }

    engine->prop_punct = ibus_property_new("PunctMode",
                                           PROP_TYPE_NORMAL,
                                           ibus_text_new_from_static_string(ja ? "日本語句読点 (、。)" : "中文标点 (，。)"),
                                           NULL,
                                           ibus_text_new_from_static_string(ja ? "句読点の切替 (Ctrl+.)" : "切换中英文标点 (Ctrl+.)"),
                                           TRUE,
                                           TRUE,
                                           PROP_STATE_UNCHECKED,
                                           NULL);
    g_object_ref_sink(engine->prop_punct);
    ibus_property_set_symbol(engine->prop_punct, ibus_text_new_from_static_string(ja ? "、。" : "，。"));
    ibus_prop_list_append(engine->prop_list, engine->prop_punct);

    engine->prop_width = ibus_property_new("WidthMode",
                                           PROP_TYPE_NORMAL,
                                           ibus_text_new_from_static_string(ja ? "半角文字" : "半角字符"),
                                           NULL,
                                           ibus_text_new_from_static_string(ja ? "全角/半角の切替 (Shift+Space)" : "切换全半角 (Shift+Space)"),
                                           TRUE,
                                           TRUE,
                                           PROP_STATE_UNCHECKED,
                                           NULL);
    g_object_ref_sink(engine->prop_width);
    ibus_property_set_symbol(engine->prop_width, ibus_text_new_from_static_string("半"));
    ibus_prop_list_append(engine->prop_list, engine->prop_width);

    IBusProperty *sep = ibus_property_new("Separator",
                                          PROP_TYPE_SEPARATOR,
                                          ibus_text_new_from_static_string(""),
                                          NULL,
                                          ibus_text_new_from_static_string(""),
                                          TRUE,
                                          TRUE,
                                          PROP_STATE_UNCHECKED,
                                          NULL);
    ibus_prop_list_append(engine->prop_list, sep);

    engine->prop_setup = ibus_property_new("Setup",
                                           PROP_TYPE_NORMAL,
                                           ibus_text_new_from_static_string(ja ? "Sora 設定…" : "Sora 首选项…"),
                                           resolve_icon_path(),
                                           ibus_text_new_from_static_string(ja ? "Sora の設定を開く" : "打开 Sora 首选项"),
                                           TRUE,
                                           TRUE,
                                           PROP_STATE_UNCHECKED,
                                           NULL);
    g_object_ref_sink(engine->prop_setup);
    ibus_prop_list_append(engine->prop_list, engine->prop_setup);
}

static void refresh_context(IBusImecoreEngine *engine) {
    if (engine->language == IME_LANGUAGE_JA) {
        return;
    }
    if (!text_input_focused(engine) || direct_input(engine) || engine->session == IME_INVALID_HANDLE) {
        return;
    }
    const gchar *app = engine->client != NULL ? engine->client : "ibus";
    if ((IBUS_ENGINE(engine)->client_capabilities & IBUS_CAP_SURROUNDING_TEXT) == 0) {
        g_clear_pointer(&engine->preceding, g_free);
        ime_session_set_context(engine->session, app, NULL);
        return;
    }
    /* libibus deduplicates initial ("", 0, 0) on the client side, so NULL on a
     * surrounding-capable context means the field is still empty. */
    const gchar *prev = engine->preceding != NULL ? engine->preceding : "";
    ime_session_set_context(engine->session, app, prev);
}

static void hide_ui(IBusEngine *engine) {
    if (engine != NULL) {
        IBusImecoreEngine *inst = (IBusImecoreEngine *)engine;
        inst->ui_visible = FALSE;
        inst->ui_generation = 0;
        inst->ui_candidate_count = 0;
    }
    ibus_engine_hide_preedit_text(engine);
    ibus_engine_hide_lookup_table(engine);
    ibus_engine_hide_auxiliary_text(engine);
}

static void update_ui(IBusImecoreEngine *engine) {
    IBusEngine *ibus = IBUS_ENGINE(engine);
    if (engine->language == IME_LANGUAGE_JA) {
        if (!text_input_focused(engine) || bypass_purpose(engine)) {
            hide_ui(ibus);
            return;
        }
        JaLoadState ja_state = ja_state_get();
        if (ja_state == JA_READY && engine->session == IME_INVALID_HANDLE) {
            ensure_session(engine);
        }
        if (!ja_ready() || engine->session == IME_INVALID_HANDLE) {
            if (ja_state == JA_UNLOADED) {
                ensure_ja_load_started(FALSE);
                ja_state = ja_state_get();
            }
            ibus_engine_hide_preedit_text(ibus);
            ibus_engine_hide_lookup_table(ibus);
            engine->ui_visible = FALSE;
            engine->ui_generation = 0;
            engine->ui_candidate_count = 0;
            if (ja_state == JA_LOADING || ja_state == JA_UNLOADED) {
                ibus_engine_update_auxiliary_text(
                    ibus,
                    ibus_text_new_from_string("Sora 日本語: 辞書を読み込み中…"),
                    TRUE);
            } else if (ja_state == JA_FAILED) {
                ibus_engine_update_auxiliary_text(
                    ibus,
                    ibus_text_new_from_string(
                        "Sora 日本語: 辞書を読み込めません（日本語データを確認してください）"),
                    TRUE);
            } else {
                ibus_engine_hide_auxiliary_text(ibus);
            }
            return;
        }
        if (direct_input(engine)) {
            hide_ui(ibus);
            return;
        }

        ime_ja_page_v1_t page;
        memset(&page, 0, sizeof(page));
        if (ime_session_get_ja_page_v1(engine->session, 0, &page) != IME_OK) {
            hide_ui(ibus);
            return;
        }
        if (!page.state.composing) {
            ime_free_ja_page_v1(&page);
            hide_ui(ibus);
            return;
        }

        const gchar *preedit = page.state.preedit != NULL ? page.state.preedit : "";
        IBusText *preedit_text = ibus_text_new_from_string(preedit);
        guint preedit_chars = (guint)g_utf8_strlen(preedit, -1);
        if (preedit_chars > 0) {
            ibus_text_append_attribute(preedit_text,
                                       IBUS_ATTR_TYPE_UNDERLINE,
                                       IBUS_ATTR_UNDERLINE_SINGLE,
                                       0,
                                       preedit_chars);
        }
        gssize max_bytes = (gssize)strlen(preedit);
        gssize clamped_bytes = page.cursor_bytes < 0
                                   ? 0
                                   : (page.cursor_bytes > max_bytes ? max_bytes
                                                                    : page.cursor_bytes);
        guint cursor = (guint)g_utf8_strlen(preedit, clamped_bytes);
        ibus_engine_update_preedit_text_with_mode(ibus,
                                                  preedit_text,
                                                  cursor,
                                                  preedit[0] != '\0',
                                                  IBUS_ENGINE_PREEDIT_CLEAR);

        if (page.aux_hint != NULL && page.aux_hint[0] != '\0') {
            gchar *hint = page.state.total_pages > 1
                              ? g_strdup_printf("%s  %d/%d", page.aux_hint,
                                                page.state.page + 1,
                                                page.state.total_pages)
                              : g_strdup(page.aux_hint);
            ibus_engine_update_auxiliary_text(ibus, ibus_text_new_from_string(hint), TRUE);
            g_free(hint);
        } else if (page.state.total_pages > 1) {
            gchar *hint = g_strdup_printf("%d/%d", page.state.page + 1,
                                          page.state.total_pages);
            ibus_engine_update_auxiliary_text(ibus, ibus_text_new_from_string(hint), TRUE);
            g_free(hint);
        } else {
            ibus_engine_hide_auxiliary_text(ibus);
        }

        guint page_size = page.state.page_size > 0 ? (guint)page.state.page_size : 9;
        if (page_size > 16) {
            page_size = 16;
        }
        guint highlighted = page.highlighted < 0 ? 0 : (guint)page.highlighted;
        if (page.state.candidate_count > 0 &&
            highlighted >= (guint)page.state.candidate_count) {
            highlighted = 0;
        }
        IBusLookupTable *table = ibus_lookup_table_new(page_size, highlighted, TRUE, FALSE);
        ibus_lookup_table_set_orientation(
            table, g_ja_options.vertical ? IBUS_ORIENTATION_VERTICAL
                                         : IBUS_ORIENTATION_HORIZONTAL);
        for (size_t i = 0; i < page.state.candidate_count; i++) {
            const gchar *word =
                page.state.candidates[i].word != NULL ? page.state.candidates[i].word : "";
            const gchar *reading = NULL;
            if (page.details != NULL && i < page.detail_count &&
                page.details[i].reading != NULL) {
                reading = page.details[i].reading;
            }
            IBusText *label;
            if (reading != NULL && reading[0] != '\0') {
                label = ibus_text_new_from_printf("%s (%s)", word, reading);
            } else {
                label = ibus_text_new_from_printf("%s", word);
            }
            ibus_lookup_table_append_candidate(table, label);
        }
        ibus_engine_update_lookup_table(ibus, table, page.state.candidate_count > 0);
        engine->ui_visible = page.state.candidate_count > 0;
        engine->ui_generation = page.generation;
        engine->ui_candidate_count = (guint)page.state.candidate_count;
        ime_free_ja_page_v1(&page);
        return;
    }
    if (engine->session == IME_INVALID_HANDLE || !text_input_focused(engine) || direct_input(engine)) {
        hide_ui(ibus);
        return;
    }

    ime_session_state_t st;
    memset(&st, 0, sizeof(st));
    int32_t cursor_bytes = 0, highlighted = 0;
    if (ime_session_get_state_with_cursor(engine->session, &st, &cursor_bytes, &highlighted) != IME_OK) {
        hide_ui(ibus);
        return;
    }

    if (!st.composing) {
        ime_free_session_state(&st);
        hide_ui(ibus);
        return;
    }

    const gchar *preedit = st.associating ? "" : (st.preedit != NULL ? st.preedit : "");
    gboolean preedit_visible = preedit[0] != '\0';
    IBusText *preedit_text = ibus_text_new_from_string(preedit);
    guint preedit_chars = (guint)g_utf8_strlen(preedit, -1);
    if (preedit_chars > 0) {
        ibus_text_append_attribute(preedit_text,
                                   IBUS_ATTR_TYPE_UNDERLINE,
                                   IBUS_ATTR_UNDERLINE_SINGLE,
                                   0,
                                   preedit_chars);
    }
    gssize max_bytes = (gssize)strlen(preedit);
    gssize clamped_bytes = cursor_bytes < 0 ? 0 : (cursor_bytes > max_bytes ? max_bytes : cursor_bytes);
    guint cursor = (guint)g_utf8_strlen(preedit, clamped_bytes);
    ibus_engine_update_preedit_text_with_mode(ibus,
                                              preedit_text,
                                              cursor,
                                              preedit_visible,
                                              IBUS_ENGINE_PREEDIT_CLEAR);

    char *aux_hint = NULL;
    if (!st.associating) {
        ime_session_get_aux_hint(engine->session, &aux_hint);
    }

    if (aux_hint != NULL && aux_hint[0] != '\0') {
        gchar *hint = st.total_pages > 1
                          ? g_strdup_printf("%s  %d/%d", aux_hint, st.page + 1, st.total_pages)
                          : g_strdup(aux_hint);
        ibus_engine_update_auxiliary_text(ibus, ibus_text_new_from_string(hint), TRUE);
        g_free(hint);
    } else if (st.total_pages > 1 || st.associating) {
        gchar *hint = g_strdup_printf("%s%d/%d", st.associating ? "联想 " : "", st.page + 1, st.total_pages);
        ibus_engine_update_auxiliary_text(ibus, ibus_text_new_from_string(hint), TRUE);
        g_free(hint);
    } else {
        ibus_engine_hide_auxiliary_text(ibus);
    }
    ime_free_string(aux_hint);

    guint page_size = st.page_size > 0 ? (guint)st.page_size : (guint)ime_config_default().page_size;
    if (page_size > 16) {
        page_size = 16;
    }
    IBusLookupTable *table = ibus_lookup_table_new(page_size, highlighted, TRUE, FALSE);
    ibus_lookup_table_set_orientation(table, options.vertical ? IBUS_ORIENTATION_VERTICAL : IBUS_ORIENTATION_HORIZONTAL);
    for (size_t i = 0; i < st.candidate_count; i++) {
        const gchar *word = st.candidates[i].word != NULL ? st.candidates[i].word : "";
        gboolean pinned = !st.associating && ime_session_candidate_pinned(engine->session, (int32_t)i);
        char *reading = NULL;
        if (!st.associating) {
            ime_session_candidate_reading(engine->session, (int32_t)i, &reading);
        }
        gboolean has_reading = reading != NULL && reading[0] != '\0';
        const gchar *pinyin = st.candidates[i].pinyin;
        gboolean annotate = !has_reading && options.show_pinyin && pinyin && *pinyin;
        IBusText *label;
        if (has_reading) {
            label = ibus_text_new_from_printf("%s (%s)%s", word, reading, pinned ? " ★" : "");
        } else {
            label = ibus_text_new_from_printf("%s%s%s%s", word, pinned ? " ★" : "",
                                              annotate ? "  " : "", annotate ? pinyin : "");
        }
        ime_free_string(reading);
        ibus_lookup_table_append_candidate(table, label);
    }
    ibus_engine_update_lookup_table(ibus, table, st.candidate_count > 0);
    ime_free_session_state(&st);
}

static gboolean session_composing(IBusImecoreEngine *engine) {
    if (engine->session == IME_INVALID_HANDLE) {
        return FALSE;
    }
    ime_session_state_t st;
    memset(&st, 0, sizeof(st));
    if (ime_session_get_state(engine->session, &st) != IME_OK) {
        return FALSE;
    }
    gboolean composing = st.composing != 0;
    ime_free_session_state(&st);
    return composing;
}

static gboolean session_actively_editing(IBusImecoreEngine *engine) {
    if (engine->session == IME_INVALID_HANDLE) {
        return FALSE;
    }
    ime_session_state_t st;
    memset(&st, 0, sizeof(st));
    if (ime_session_get_state(engine->session, &st) != IME_OK) {
        return FALSE;
    }
    gboolean editing = st.composing != 0 && st.associating == 0;
    ime_free_session_state(&st);
    return editing;
}

static void commit_text(IBusImecoreEngine *engine, const gchar *text) {
    if (text == NULL || text[0] == '\0') {
        return;
    }
    ibus_engine_commit_text(IBUS_ENGINE(engine), ibus_text_new_from_string(text));
}

static gboolean select_on_page(IBusImecoreEngine *engine, int32_t page_index) {
    ime_select_result_t res;
    memset(&res, 0, sizeof(res));
    if (ime_session_select_on_page(engine->session, page_index, &res) != IME_OK) {
        return FALSE;
    }
    gboolean handled = res.handled != 0;
    if (res.done && res.committed != NULL && res.committed[0] != '\0') {
        commit_text(engine, res.committed);
    }
    ime_free_select_result(&res);
    if (handled) {
        update_ui(engine);
    }
    return handled;
}

static gboolean ja_ui_current(IBusImecoreEngine *engine) {
    if (engine == NULL || engine->language != IME_LANGUAGE_JA ||
        !engine->ui_visible || engine->session == IME_INVALID_HANDLE) {
        return FALSE;
    }
    ime_ja_page_v1_t page;
    memset(&page, 0, sizeof(page));
    if (ime_session_get_ja_page_v1(engine->session, 0, &page) != IME_OK) {
        return FALSE;
    }
    gboolean current = page.generation == engine->ui_generation &&
                       page.state.composing != 0;
    ime_free_ja_page_v1(&page);
    return current;
}

static void take_surrounding(IBusImecoreEngine *engine,
                             IBusText *text,
                             guint cursor_pos,
                             guint anchor_pos) {
    g_clear_pointer(&engine->preceding, g_free);
    if (text == NULL) {
        return;
    }
    const gchar *full = ibus_text_get_text(text);
    if (full == NULL) {
        return;
    }
    if (full[0] == '\0') {
        engine->preceding = g_strdup("");
        return;
    }
    if (!g_utf8_validate(full, -1, NULL)) {
        return;
    }
    glong chars = g_utf8_strlen(full, -1);
    if (cursor_pos > (guint)chars) {
        cursor_pos = (guint)chars;
    }
    if (anchor_pos > (guint)chars) {
        anchor_pos = (guint)chars;
    }
    guint eff_pos = cursor_pos < anchor_pos ? cursor_pos : anchor_pos;
    const gchar *end = g_utf8_offset_to_pointer(full, (glong)eff_pos);
    const gchar *start = end;
    int kept = 0;
    while (start > full && kept < 32) {
        start = g_utf8_prev_char(start);
        kept++;
    }
    engine->preceding = g_strndup(start, (gsize)(end - start));
}

static gboolean is_ja_word_key(guint keyval) {
    return (keyval >= '0' && keyval <= '9') ||
           (keyval >= 'A' && keyval <= 'Z') ||
           (keyval >= 'a' && keyval <= 'z') ||
           (keyval >= IBUS_KEY_KP_0 && keyval <= IBUS_KEY_KP_9);
}

static gboolean ibus_imecore_engine_process_key_event(IBusEngine *ibus,
                                                     guint keyval,
                                                     guint keycode,
                                                     guint state) {
    (void)keycode;
    IBusImecoreEngine *engine = (IBusImecoreEngine *)ibus;
    if (engine->language == IME_LANGUAGE_JA &&
        ja_ready() && engine->session == IME_INVALID_HANDLE) {
        ensure_session(engine);
    }
    if (engine->language == IME_LANGUAGE_JA &&
        (!ja_ready() || engine->session == IME_INVALID_HANDLE)) {
        if (engine->focus == FOCUS_CHECKING) {
            engine->focus = FOCUS_KEY_ONLY;
        }
        gboolean bypass = bypass_purpose(engine);
        gboolean has_mod = (state & (IBUS_CONTROL_MASK | IBUS_MOD1_MASK |
                                     IBUS_MOD4_MASK | IBUS_SUPER_MASK |
                                     IBUS_META_MASK | IBUS_HYPER_MASK)) != 0;
        if (!(state & IBUS_RELEASE_MASK) && !bypass && !has_mod &&
            text_input_focused(engine)) {
            if (is_ja_word_key(keyval)) {
                engine->ja_passthrough = TRUE;
            }
        }
        if (bypass) {
            engine->ja_passthrough = FALSE;
            hide_ui(ibus);
        } else if (engine->focus != FOCUS_NONE) {
            update_ui(engine);
        }
        return FALSE;
    }
    if (!dict_ready() || engine->session == IME_INVALID_HANDLE) {
        return FALSE;
    }
    if (engine->focus == FOCUS_CHECKING) {
        // The key and its synthetic FocusIn arrived in the same daemon dispatch.
        // Do not let the pending focus reply re-enable later keys in this burst.
        engine->focus = FOCUS_KEY_ONLY;
    }
    if (!text_input_focused(engine) || bypass_purpose(engine)) {
        clear_pending_shift(engine);
        if (session_composing(engine)) {
            enter_direct(engine);
        }
        return FALSE;
    }

    sync_instance_preferences_if_needed(engine);

    gboolean release = (state & IBUS_RELEASE_MASK) != 0;
    gboolean shift = (state & IBUS_SHIFT_MASK) != 0;
    gboolean ctrl = (state & IBUS_CONTROL_MASK) != 0;
    gboolean caps_lock = (state & IBUS_LOCK_MASK) != 0;
    gboolean shortcut = (state & (IBUS_MOD1_MASK | IBUS_MOD4_MASK | IBUS_SUPER_MASK |
                                  IBUS_META_MASK | IBUS_HYPER_MASK)) != 0;
    gint64 now = g_get_monotonic_time();
    gboolean tap = release &&
                   engine->pending_shift == keyval &&
                   keyval != 0 &&
                   (now - engine->pending_shift_us) <= SHIFT_TAP_TIMEOUT_US;
    clear_pending_shift(engine);
    if (shortcut || (release && !tap)) {
        return FALSE;
    }
    if (!release && (keyval == IBUS_KEY_Shift_L || keyval == IBUS_KEY_Shift_R)) {
        if (!ctrl && !shift) {
            engine->pending_shift = keyval;
            engine->pending_shift_us = now;
        }
        return FALSE;
    }
    gboolean is_space_key = (keyval == IBUS_KEY_space || keyval == IBUS_KEY_KP_Space);
    const ime_desktop_options_t *opts = language_options(engine->language);
    gboolean lang_direct = language_direct(engine->language);
    if ((opts->shift_switch && tap && !ctrl) ||
        (opts->ctrl_space_switch && is_space_key && ctrl && !shift)) {
        if (!lang_direct) {
            if (engine->language == IME_LANGUAGE_JA) {
                if (session_composing(engine)) {
                    ime_select_result_t res = {0};
                    if (ime_session_process_key(engine->session, IBUS_KEY_Return,
                                                0, 0, &res) == IME_OK) {
                        if (res.done) {
                            commit_text(engine, res.committed);
                        }
                        ime_free_select_result(&res);
                    }
                }
            } else {
                gchar *raw = NULL;
                if (ime_session_commit_raw(engine->session, &raw) == IME_OK) {
                    commit_text(engine, raw);
                }
                ime_free_string(raw);
            }
        }
        set_language_direct(engine->language, !lang_direct);
        enter_direct(engine);
        sync_properties(engine, TRUE);
        return TRUE;
    }
    if (release) {
        return FALSE;
    }
    if (lang_direct) {
        engine->ja_passthrough = FALSE;
        return FALSE;
    }

    if (engine->language == IME_LANGUAGE_JA && engine->ja_passthrough) {
        if (ctrl) {
            engine->ja_passthrough = FALSE;
            return FALSE;
        }
        if (is_ja_word_key(keyval)) {
            return FALSE;
        }
        // Non-word delimiter ends load-time passthrough; fall through so
        // punctuation and spaces follow normal Japanese idle rules.
        engine->ja_passthrough = FALSE;
    }

    if (engine->language == IME_LANGUAGE_ZH_HANS) {
        gboolean allowed_ctrl = (!shift && (keyval == IBUS_KEY_period ||
                                            keyval == IBUS_KEY_Up ||
                                            keyval == IBUS_KEY_Down ||
                                            keyval == IBUS_KEY_Delete ||
                                            keyval == IBUS_KEY_KP_Up ||
                                            keyval == IBUS_KEY_KP_Down ||
                                            keyval == IBUS_KEY_KP_Delete)) ||
                                (shift && (keyval == IBUS_KEY_F || keyval == IBUS_KEY_f));
        if (ctrl && !allowed_ctrl) {
            return FALSE;
        }

        if (caps_lock && !ctrl && !(shift && is_space_key)) {
            int32_t fw = 0;
            ime_session_get_modes(engine->session, &fw, NULL, NULL);
            if (!fw) {
                if (session_actively_editing(engine)) {
                    gchar *raw = NULL;
                    if (ime_session_commit_raw(engine->session, &raw) == IME_OK) {
                        commit_text(engine, raw);
                    }
                    ime_free_string(raw);
                    update_ui(engine);
                } else if (session_composing(engine)) {
                    enter_direct(engine);
                }
                return FALSE;
            }
        }
        refresh_context(engine);
    } else {
        gboolean allowed_ja_ctrl = !shift && (keyval == IBUS_KEY_period);
        if (ctrl && !allowed_ja_ctrl) {
            return FALSE;
        }
        if (caps_lock && !ctrl && !(shift && is_space_key)) {
            int32_t fw = 0;
            ime_session_get_modes(engine->session, &fw, NULL, NULL);
            if (!fw) {
                if (session_composing(engine)) {
                    ime_select_result_t res = {0};
                    if (ime_session_process_key(engine->session, IBUS_KEY_Return,
                                                0, 0, &res) == IME_OK) {
                        if (res.done) {
                            commit_text(engine, res.committed);
                        }
                        ime_free_select_result(&res);
                    }
                    update_ui(engine);
                }
                return FALSE;
            }
        }
    }

    ime_select_result_t res = {0};
    if (ime_session_process_key(engine->session, keyval, shift, ctrl, &res) != IME_OK) {
        return FALSE;
    }
    gboolean handled = res.handled != 0;
    if (res.done) {
        commit_text(engine, res.committed);
    }
    ime_free_select_result(&res);
    sync_properties(engine, TRUE);
    update_ui(engine);
    return handled;
}

static void ibus_imecore_engine_enable(IBusEngine *ibus) {
    IBusImecoreEngine *engine = (IBusImecoreEngine *)ibus;
    if (engine->language == IME_LANGUAGE_JA) {
        ensure_ja_load_started(TRUE);
        ensure_session(engine);
        sync_properties(engine, TRUE);
        if (text_input_focused(engine)) {
            update_ui(engine);
        }
        register_properties(engine);
        return;
    }
    /* Notify input contexts that this engine utilizes surrounding text. */
    ibus_engine_get_surrounding_text(ibus, NULL, NULL, NULL);
    register_properties(engine);
}

static void accept_text_focus(IBusImecoreEngine *engine) {
    engine->focus = FOCUS_TEXT;
    engine->ja_passthrough = FALSE;
    maybe_reload_preferences(engine, FALSE);
    if (engine->language == IME_LANGUAGE_JA) {
        ensure_ja_load_started(FALSE);
        ensure_session(engine);
    } else {
        maybe_reload_custom_dict(FALSE);
    }
    register_properties(engine);
    if (direct_input(engine)) {
        enter_direct(engine);
        return;
    }
    if (engine->language == IME_LANGUAGE_JA) {
        update_ui(engine);
        return;
    }
    if ((IBUS_ENGINE(engine)->client_capabilities & IBUS_CAP_SURROUNDING_TEXT) != 0) {
        ibus_engine_get_surrounding_text(IBUS_ENGINE(engine), NULL, NULL, NULL);
    }
    refresh_context(engine);
    update_ui(engine);
}

static void ibus_imecore_engine_focus_out(IBusEngine *ibus) {
    IBusImecoreEngine *engine = (IBusImecoreEngine *)ibus;
    engine->focus_serial++;
    clear_pending_shift(engine);
    engine->focus = FOCUS_NONE;
    enter_direct(engine);
}

typedef struct {
    GWeakRef engine;
    guint serial;
} FocusCheck;

static void check_focus_done(GObject *source, GAsyncResult *result, gpointer data) {
    FocusCheck *check = data;
    IBusImecoreEngine *engine = g_weak_ref_get(&check->engine);
    gchar *path = ibus_bus_current_input_context_async_finish(IBUS_BUS(source), result, NULL);
    if (engine && engine->focus_serial == check->serial && engine->focus == FOCUS_CHECKING) {
        if (path && g_strcmp0(path, engine->context_path) == 0) {
            accept_text_focus(engine);
        } else {
            ibus_imecore_engine_focus_out(IBUS_ENGINE(engine));
        }
    }
    g_free(path);
    g_clear_object(&engine);
    g_weak_ref_clear(&check->engine);
    g_free(check);
}

static void ibus_imecore_engine_focus_in_id(IBusEngine *ibus,
                                           const gchar *path,
                                           const gchar *client) {
    IBusImecoreEngine *engine = (IBusImecoreEngine *)ibus;
    if (!client || g_str_has_prefix(client, "fake")) {
        ibus_imecore_engine_focus_out(ibus);
        return;
    }
    gboolean returning = g_strcmp0(engine->context_path, path) == 0;
    if (!returning) {
        g_clear_pointer(&engine->preceding, g_free);
        g_free(engine->context_path);
        engine->context_path = g_strdup(path);
    }
    g_free(engine->client);
    engine->client = g_strdup(client);
    if (!returning || engine->focus == FOCUS_TEXT) {
        accept_text_focus(engine);
        return;
    }

    // ibus-daemon implicitly focuses a blurred context inside ProcessKeyEvent.
    // Query the current path asynchronously on the same bus. A key that caused
    // the focus is already queued ahead of this reply, without a timing cutoff.
    engine->focus = FOCUS_CHECKING;
    FocusCheck *check = g_new0(FocusCheck, 1);
    g_weak_ref_init(&check->engine, engine);
    check->serial = ++engine->focus_serial;
    IBusBus *bus = ibus_bus_new(); // process-wide shared IBus connection
    ibus_bus_current_input_context_async(bus, -1, NULL, check_focus_done, check);
    g_object_unref(bus);
}

static void ibus_imecore_engine_focus_out_id(IBusEngine *ibus, const gchar *path) {
    IBusImecoreEngine *engine = (IBusImecoreEngine *)ibus;
    if (!engine->context_path || g_strcmp0(path, engine->context_path) == 0) {
        ibus_imecore_engine_focus_out(ibus);
    }
}

// Older daemons can send a plain FocusIn before discovering FocusId.
static void ibus_imecore_engine_focus_in(IBusEngine *ibus) {
    accept_text_focus((IBusImecoreEngine *)ibus);
}

static void ibus_imecore_engine_set_cursor_location(IBusEngine *ibus,
                                                    gint x, gint y, gint w, gint h) {
    IBusImecoreEngine *engine = (IBusImecoreEngine *)ibus;
    // After implicit focus, the daemon can coalesce a real FocusIn for the
    // same widget. Accept point carets (w == 0 && h == 0, non-zero x/y) as well.
    if (engine->focus == FOCUS_KEY_ONLY && (x != 0 || y != 0 || w > 0 || h > 0)) {
        accept_text_focus(engine);
    }
}

static void ibus_imecore_engine_set_capabilities(IBusEngine *ibus, guint caps) {
    if (IBUS_ENGINE_CLASS(ibus_imecore_engine_parent_class)->set_capabilities != NULL) {
        IBUS_ENGINE_CLASS(ibus_imecore_engine_parent_class)->set_capabilities(ibus, caps);
    }
    IBusImecoreEngine *engine = (IBusImecoreEngine *)ibus;
    if ((caps & IBUS_CAP_SURROUNDING_TEXT) == 0) {
        g_clear_pointer(&engine->preceding, g_free);
    } else if (engine->language == IME_LANGUAGE_ZH_HANS &&
               text_input_focused(engine) && !direct_input(engine)) {
        ibus_engine_get_surrounding_text(ibus, NULL, NULL, NULL);
    }
}

static void ibus_imecore_engine_reset(IBusEngine *ibus) {
    IBusImecoreEngine *engine = (IBusImecoreEngine *)ibus;
    clear_pending_shift(engine);
    engine->ja_passthrough = FALSE;
    if (engine->session != IME_INVALID_HANDLE) {
        ime_session_reset(engine->session);
    }
    update_ui(engine);
}

static void ibus_imecore_engine_page_up(IBusEngine *ibus) {
    IBusImecoreEngine *engine = (IBusImecoreEngine *)ibus;
    clear_pending_shift(engine);
    if (text_input_focused(engine) && !direct_input(engine) && session_composing(engine)) {
        if (engine->language == IME_LANGUAGE_JA && !ja_ui_current(engine)) {
            return;
        }
        ime_session_page_prev(engine->session);
        update_ui(engine);
    }
}

static void ibus_imecore_engine_page_down(IBusEngine *ibus) {
    IBusImecoreEngine *engine = (IBusImecoreEngine *)ibus;
    clear_pending_shift(engine);
    if (text_input_focused(engine) && !direct_input(engine) && session_composing(engine)) {
        if (engine->language == IME_LANGUAGE_JA && !ja_ui_current(engine)) {
            return;
        }
        ime_session_page_next(engine->session);
        update_ui(engine);
    }
}

static void ibus_imecore_engine_cursor_up(IBusEngine *ibus) {
    IBusImecoreEngine *engine = (IBusImecoreEngine *)ibus;
    clear_pending_shift(engine);
    if (text_input_focused(engine) && !direct_input(engine) && session_composing(engine)) {
        if (engine->language == IME_LANGUAGE_JA && !ja_ui_current(engine)) {
            return;
        }
        ime_select_result_t res = {0};
        if (ime_session_process_key(engine->session, IBUS_KEY_Up, 0, 0, &res) == IME_OK) {
            ime_free_select_result(&res);
            update_ui(engine);
        }
    }
}

static void ibus_imecore_engine_cursor_down(IBusEngine *ibus) {
    IBusImecoreEngine *engine = (IBusImecoreEngine *)ibus;
    clear_pending_shift(engine);
    if (text_input_focused(engine) && !direct_input(engine) && session_composing(engine)) {
        if (engine->language == IME_LANGUAGE_JA && !ja_ui_current(engine)) {
            return;
        }
        ime_select_result_t res = {0};
        if (ime_session_process_key(engine->session, IBUS_KEY_Down, 0, 0, &res) == IME_OK) {
            ime_free_select_result(&res);
            update_ui(engine);
        }
    }
}

static void ibus_imecore_engine_candidate_clicked(IBusEngine *ibus,
                                                 guint index,
                                                 guint button,
                                                 guint state) {
    (void)button;
    (void)state;
    IBusImecoreEngine *engine = (IBusImecoreEngine *)ibus;
    clear_pending_shift(engine);
    if (text_input_focused(engine) && !direct_input(engine) && engine->session != IME_INVALID_HANDLE) {
        if (engine->language == IME_LANGUAGE_JA &&
            (!ja_ui_current(engine) || index >= engine->ui_candidate_count)) {
            return;
        }
        select_on_page(engine, (int32_t)index);
    }
}

static void ibus_imecore_engine_property_activate(IBusEngine *ibus,
                                                 const gchar *prop_name,
                                                 guint prop_state) {
    (void)prop_state;
    IBusImecoreEngine *engine = (IBusImecoreEngine *)ibus;
    clear_pending_shift(engine);
    if (prop_name == NULL) {
        return;
    }
    if (g_strcmp0(prop_name, "Setup") == 0) {
        launch_preferences();
        return;
    }
    if (!language_ready(engine->language) || engine->session == IME_INVALID_HANDLE ||
        bypass_purpose(engine)) {
        return;
    }
    maybe_reload_preferences(engine, FALSE);

    gboolean lang_direct = language_direct(engine->language);
    if (g_strcmp0(prop_name, "InputMode") == 0) {
        if (!lang_direct) {
            if (engine->language == IME_LANGUAGE_JA) {
                if (session_composing(engine)) {
                    ime_select_result_t res = {0};
                    if (ime_session_process_key(engine->session, IBUS_KEY_Return,
                                                0, 0, &res) == IME_OK) {
                        if (res.done) {
                            commit_text(engine, res.committed);
                        }
                        ime_free_select_result(&res);
                    }
                }
            } else {
                gchar *raw = NULL;
                if (ime_session_commit_raw(engine->session, &raw) == IME_OK) {
                    commit_text(engine, raw);
                }
                ime_free_string(raw);
            }
        }
        set_language_direct(engine->language, !lang_direct);
        lang_direct = !lang_direct;
        if (lang_direct) {
            enter_direct(engine);
        } else if (text_input_focused(engine)) {
            if (engine->language == IME_LANGUAGE_ZH_HANS) {
                refresh_context(engine);
            }
            update_ui(engine);
        }
        sync_properties(engine, TRUE);
        return;
    }

    int32_t fw = 0, ap = 0, trad = 0;
    if (ime_session_get_modes(engine->session, &fw, &ap, &trad) != IME_OK) {
        return;
    }
    if (g_strcmp0(prop_name, "TradMode") == 0) {
        if (engine->language == IME_LANGUAGE_JA) {
            return;
        }
        trad = !trad;
    } else if (g_strcmp0(prop_name, "PunctMode") == 0 && !lang_direct) {
        ap = !ap;
    } else if (g_strcmp0(prop_name, "WidthMode") == 0 && !lang_direct) {
        fw = !fw;
    } else {
        return;
    }
    ime_session_set_modes(engine->session, fw, ap, trad);
    sync_properties(engine, TRUE);
    if (text_input_focused(engine) && !direct_input(engine)) {
        update_ui(engine);
    }
}

static void ibus_imecore_engine_set_surrounding_text(IBusEngine *ibus,
                                                    IBusText *text,
                                                    guint cursor_index,
                                                    guint anchor_pos) {
    IBusImecoreEngine *engine = (IBusImecoreEngine *)ibus;
    if (engine->language == IME_LANGUAGE_JA) {
        if (cursor_index != anchor_pos) {
            clear_pending_shift(engine);
        }
        if (direct_input(engine)) {
            g_clear_pointer(&engine->preceding, g_free);
            enter_direct(engine);
            return;
        }
        if (engine->focus == FOCUS_NONE || engine->focus == FOCUS_CHECKING) {
            return;
        }
        if (engine->focus == FOCUS_KEY_ONLY) {
            accept_text_focus(engine);
            return;
        }
        if (text_input_focused(engine) && !session_actively_editing(engine)) {
            update_ui(engine);
        }
        return;
    }
    if (cursor_index != anchor_pos) {
        /* Shift+Click mouse selection must not trigger a Shift-tap mode switch. */
        clear_pending_shift(engine);
    }
    if (direct_input(engine)) {
        g_clear_pointer(&engine->preceding, g_free);
        enter_direct(engine);
        return;
    }
    if (engine->focus == FOCUS_NONE) {
        return;
    }
    if (engine->focus == FOCUS_CHECKING) {
        take_surrounding(engine, text, cursor_index, anchor_pos);
        return;
    }
    if (engine->focus == FOCUS_KEY_ONLY) {
        take_surrounding(engine, text, cursor_index, anchor_pos);
        accept_text_focus(engine);
        return;
    }
    if (text_input_focused(engine) && !session_actively_editing(engine)) {
        take_surrounding(engine, text, cursor_index, anchor_pos);
        refresh_context(engine);
        update_ui(engine);
    }
}

static void ibus_imecore_engine_set_content_type(IBusEngine *ibus,
                                                guint purpose,
                                                guint hints) {
    IBusImecoreEngine *engine = (IBusImecoreEngine *)ibus;
    clear_pending_shift(engine);
    engine->purpose = purpose;
    engine->hints = hints;
    if (engine->session != IME_INVALID_HANDLE) {
        ime_session_set_private(engine->session, (hints & IBUS_INPUT_HINT_PRIVATE) != 0);
    }
    sync_properties(engine, TRUE);
    if (direct_input(engine)) {
        g_clear_pointer(&engine->preceding, g_free);
        enter_direct(engine);
        return;
    }
    if (engine->language == IME_LANGUAGE_ZH_HANS) {
        refresh_context(engine);
    }
    update_ui(engine);
}

static void ibus_imecore_engine_init(IBusImecoreEngine *engine) {
    engine->language = IME_LANGUAGE_ZH_HANS;
    engine->session = IME_INVALID_HANDLE;
    engine->preceding = NULL;
    engine->client = g_strdup("ibus");
    engine->purpose = IBUS_INPUT_PURPOSE_FREE_FORM;
    engine->hints = IBUS_INPUT_HINT_NONE;
    clear_pending_shift(engine);
    engine->focus = FOCUS_NONE;
    engine->pref_gen = 0;
    engine->ja_passthrough = FALSE;
    engine->ui_visible = FALSE;
    engine->ui_generation = 0;
    engine->ui_candidate_count = 0;
    engine->prop_list = NULL;
    engine->prop_input_mode = NULL;
    engine->prop_trad = NULL;
    engine->prop_punct = NULL;
    engine->prop_width = NULL;
    engine->prop_setup = NULL;
    engine->props_registered = FALSE;
}

static void ibus_imecore_engine_constructed(GObject *object) {
    G_OBJECT_CLASS(ibus_imecore_engine_parent_class)->constructed(object);
    IBusImecoreEngine *engine = (IBusImecoreEngine *)object;
    const gchar *name = ibus_engine_get_name(IBUS_ENGINE(engine));
    engine->language = (name != NULL && g_strcmp0(name, "sora-ja") == 0)
                           ? IME_LANGUAGE_JA
                           : IME_LANGUAGE_ZH_HANS;
    init_properties(engine);
    if (g_instances == NULL) {
        g_instances = g_ptr_array_new();
    }
    g_ptr_array_add(g_instances, engine);
    if (engine->language == IME_LANGUAGE_JA) {
        ensure_ja_load_started(TRUE);
    }
    ensure_session(engine);
    sync_properties(engine, FALSE);
}

static void ibus_imecore_engine_finalize(GObject *object) {
    IBusImecoreEngine *engine = (IBusImecoreEngine *)object;
    if (g_instances != NULL) {
        g_ptr_array_remove_fast(g_instances, engine);
    }
    if (engine->session != IME_INVALID_HANDLE) {
        ime_session_free(engine->session);
        engine->session = IME_INVALID_HANDLE;
    }
    g_clear_object(&engine->prop_input_mode);
    g_clear_object(&engine->prop_trad);
    g_clear_object(&engine->prop_punct);
    g_clear_object(&engine->prop_width);
    g_clear_object(&engine->prop_setup);
    g_clear_object(&engine->prop_list);
    g_free(engine->preceding);
    g_free(engine->context_path);
    g_free(engine->client);
    G_OBJECT_CLASS(ibus_imecore_engine_parent_class)->finalize(object);
}

static void ibus_imecore_engine_class_init(IBusImecoreEngineClass *klass) {
    IBusEngineClass *engine_class = IBUS_ENGINE_CLASS(klass);
    GObjectClass *object_class = G_OBJECT_CLASS(klass);

    engine_class->process_key_event = ibus_imecore_engine_process_key_event;
    engine_class->enable = ibus_imecore_engine_enable;
    engine_class->disable = ibus_imecore_engine_focus_out;
    engine_class->focus_in = ibus_imecore_engine_focus_in;
    engine_class->focus_out = ibus_imecore_engine_focus_out;
    engine_class->reset = ibus_imecore_engine_reset;
    engine_class->page_up = ibus_imecore_engine_page_up;
    engine_class->page_down = ibus_imecore_engine_page_down;
    engine_class->cursor_up = ibus_imecore_engine_cursor_up;
    engine_class->cursor_down = ibus_imecore_engine_cursor_down;
    engine_class->candidate_clicked = ibus_imecore_engine_candidate_clicked;
    engine_class->property_activate = ibus_imecore_engine_property_activate;
    engine_class->set_surrounding_text = ibus_imecore_engine_set_surrounding_text;
    engine_class->set_content_type = ibus_imecore_engine_set_content_type;
    engine_class->set_capabilities = ibus_imecore_engine_set_capabilities;
    engine_class->focus_in_id = ibus_imecore_engine_focus_in_id;
    engine_class->focus_out_id = ibus_imecore_engine_focus_out_id;
    engine_class->set_cursor_location = ibus_imecore_engine_set_cursor_location;
    object_class->constructed = ibus_imecore_engine_constructed;
    object_class->finalize = ibus_imecore_engine_finalize;
}
