#include "engine.h"

#include <glib.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

#include "imecore.h"
#include "../user_dictionary.h"

typedef struct _IBusImecoreEngine IBusImecoreEngine;
typedef struct _IBusImecoreEngineClass IBusImecoreEngineClass;

typedef enum {
    FOCUS_NONE,
    FOCUS_CHECKING,
    FOCUS_KEY_ONLY,
    FOCUS_TEXT
} FocusState;

struct _IBusImecoreEngine {
    IBusEngine parent;
    ime_session_t session;
    gchar *preceding;
    gchar *client;
    guint purpose;
    guint hints;
    FocusState focus;
    gchar *context_path;
    guint focus_serial;
    guint pending_shift;
};

struct _IBusImecoreEngineClass {
    IBusEngineClass parent;
};

G_DEFINE_TYPE(IBusImecoreEngine, ibus_imecore_engine, IBUS_TYPE_ENGINE)

static ime_engine_t g_engine = IME_INVALID_HANDLE;
static gboolean g_direct = FALSE;
static ime_desktop_options_t options = {0, 0, 0, 1, 1};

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

static gboolean dict_ready(void) {
    return g_engine != IME_INVALID_HANDLE;
}

static void hide_ui(IBusEngine *engine);

gboolean ibus_imecore_engine_setup(void) {
    if (dict_ready()) {
        return TRUE;
    }

    ime_config_t cfg = ime_config_default();
    g_engine = ime_engine_new(&cfg);
    if (g_engine == IME_INVALID_HANDLE) {
        g_printerr("imecore: failed to create engine\n");
        return FALSE;
    }

    gchar *data_dir = default_data_dir();
    int32_t count = 0;
    if (ime_engine_load_data_dir(g_engine, data_dir, &count) != IME_OK || count <= 0) {
        gchar buf[256] = {0};
        ime_last_error(buf, sizeof(buf));
        g_printerr("imecore: failed to load data dir %s: %s\n", data_dir, buf);
        g_free(data_dir);
        ime_engine_free(g_engine);
        g_engine = IME_INVALID_HANDLE;
        return FALSE;
    }
    g_free(data_dir);

    gchar *path = default_user_dict_path();
    open_desktop_user_dictionary(g_engine, path);
    g_free(path);
    return TRUE;
}

void ibus_imecore_engine_teardown(void) {
    if (dict_ready()) {
        if (ime_engine_free(g_engine) != IME_OK) {
            gchar buf[256] = {0};
            ime_last_error(buf, sizeof(buf));
            g_printerr("imecore: failed to save user dictionary: %s\n", buf);
        }
        g_engine = IME_INVALID_HANDLE;
    }
}

static gboolean password_field(IBusImecoreEngine *engine) {
    return engine->purpose == IBUS_INPUT_PURPOSE_PASSWORD ||
           engine->purpose == IBUS_INPUT_PURPOSE_PIN;
}

static gboolean direct_input(IBusImecoreEngine *engine) {
    return g_direct || password_field(engine);
}

static gboolean text_input_focused(IBusImecoreEngine *engine) {
    return engine->focus == FOCUS_TEXT;
}

static void refresh_context(IBusImecoreEngine *engine) {
    if (!text_input_focused(engine) || direct_input(engine) || engine->session == IME_INVALID_HANDLE) {
        return;
    }
    const gchar *app = engine->client != NULL ? engine->client : "ibus";
    const gchar *prev = engine->preceding != NULL ? engine->preceding : "";
    ime_session_set_context(engine->session, app, prev);
}

static void enter_direct(IBusImecoreEngine *engine) {
    if (engine->session != IME_INVALID_HANDLE) {
        ime_session_reset(engine->session);
    }
    hide_ui(IBUS_ENGINE(engine));
}

static void hide_ui(IBusEngine *engine) {
    ibus_engine_hide_preedit_text(engine);
    ibus_engine_hide_lookup_table(engine);
    ibus_engine_hide_auxiliary_text(engine);
}

static void update_ui(IBusImecoreEngine *engine) {
    IBusEngine *ibus = IBUS_ENGINE(engine);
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
    IBusText *preedit_text = ibus_text_new_from_string(preedit);
    guint cursor = (guint)g_utf8_strlen(preedit, cursor_bytes);
    ibus_engine_update_preedit_text(ibus, preedit_text, cursor, preedit[0] != '\0');

    if (st.total_pages > 1 || st.associating) {
        gchar *hint = g_strdup_printf("%s%d/%d", st.associating ? "联想 " : "", st.page + 1, st.total_pages);
        ibus_engine_update_auxiliary_text(ibus, ibus_text_new_from_string(hint), TRUE);
        g_free(hint);
    } else {
        ibus_engine_hide_auxiliary_text(ibus);
    }
    guint page_size = st.page_size > 0 ? (guint)st.page_size : (guint)ime_config_default().page_size;
    if (page_size > 16) {
        page_size = 16;
    }
    IBusLookupTable *table = ibus_lookup_table_new(page_size, highlighted, TRUE, FALSE);
    ibus_lookup_table_set_orientation(table, options.vertical ? IBUS_ORIENTATION_VERTICAL : IBUS_ORIENTATION_HORIZONTAL);
    for (size_t i = 0; i < st.candidate_count; i++) {
        const gchar *word = st.candidates[i].word != NULL ? st.candidates[i].word : "";
        gboolean pinned = !st.associating && ime_session_candidate_pinned(engine->session, (int32_t)i);
        const gchar *pinyin = st.candidates[i].pinyin;
        gboolean annotate = options.show_pinyin && pinyin && *pinyin;
        IBusText *label = ibus_text_new_from_printf("%s%s%s%s", word, pinned ? " ★" : "",
                                                  annotate ? "  " : "", annotate ? pinyin : "");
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
        refresh_context(engine);
    }
    ime_free_select_result(&res);
    if (handled) {
        update_ui(engine);
    }
    return handled;
}

static void take_surrounding(IBusImecoreEngine *engine, IBusText *text, guint cursor_pos) {
    g_free(engine->preceding);
    engine->preceding = NULL;
    if (text == NULL) {
        return;
    }
    const gchar *full = ibus_text_get_text(text);
    if (full == NULL || full[0] == '\0') {
        return;
    }
    glong chars = g_utf8_strlen(full, -1);
    if (cursor_pos > (guint)chars) {
        cursor_pos = (guint)chars;
    }
    const gchar *end = g_utf8_offset_to_pointer(full, (glong)cursor_pos);
    const gchar *start = end;
    int kept = 0;
    while (start > full && kept < 32) {
        start = g_utf8_prev_char(start);
        kept++;
    }
    engine->preceding = g_strndup(start, (gsize)(end - start));
}

static gboolean ibus_imecore_engine_process_key_event(IBusEngine *ibus,
                                                     guint keyval,
                                                     guint keycode,
                                                     guint state) {
    (void)keycode;
    IBusImecoreEngine *engine = (IBusImecoreEngine *)ibus;
    if (!dict_ready() || engine->session == IME_INVALID_HANDLE) {
        return FALSE;
    }
    if (engine->focus == FOCUS_CHECKING) {
        // The key and its synthetic FocusIn arrived in the same daemon dispatch.
        // Do not let the pending focus reply re-enable later keys in this burst.
        engine->focus = FOCUS_KEY_ONLY;
    }
    if (!text_input_focused(engine) || password_field(engine)) {
        engine->pending_shift = 0;
        if (session_composing(engine)) {
            enter_direct(engine);
        }
        return FALSE;
    }

    gboolean release = (state & IBUS_RELEASE_MASK) != 0;
    gboolean shift = (state & IBUS_SHIFT_MASK) != 0;
    gboolean ctrl = (state & IBUS_CONTROL_MASK) != 0;
    gboolean shortcut = (state & (IBUS_MOD1_MASK | IBUS_MOD4_MASK | IBUS_SUPER_MASK |
                                  IBUS_META_MASK | IBUS_HYPER_MASK)) != 0;
    gboolean tap = release && engine->pending_shift == keyval && keyval != 0;
    engine->pending_shift = 0;
    if (shortcut || (release && !tap)) {
        return FALSE;
    }
    if (!release && (keyval == IBUS_KEY_Shift_L || keyval == IBUS_KEY_Shift_R)) {
        if (!ctrl && !shift) {
            engine->pending_shift = keyval;
        }
        return FALSE;
    }
    if ((options.shift_switch && tap && !ctrl) ||
        (options.ctrl_space_switch && keyval == IBUS_KEY_space && ctrl && !shift)) {
        if (!g_direct) {
            gchar *raw = NULL;
            if (ime_session_commit_raw(engine->session, &raw) == IME_OK) {
                commit_text(engine, raw);
            }
            ime_free_string(raw);
        }
        g_direct = !g_direct;
        enter_direct(engine);
        return TRUE;
    }
    if (g_direct || (ctrl && keyval != IBUS_KEY_period && keyval != IBUS_KEY_Up &&
                     keyval != IBUS_KEY_Down && keyval != IBUS_KEY_Delete)) {
        return FALSE;
    }

    ibus_engine_get_surrounding_text(ibus, NULL, NULL, NULL);
    refresh_context(engine);
    ime_select_result_t res = {0};
    if (ime_session_process_key(engine->session, keyval, shift, ctrl, &res) != IME_OK) {
        return FALSE;
    }
    gboolean handled = res.handled != 0;
    if (res.done) {
        commit_text(engine, res.committed);
    }
    ime_free_select_result(&res);
    update_ui(engine);
    return handled;
}

static void ibus_imecore_engine_enable(IBusEngine *ibus) {
    ibus_engine_get_surrounding_text(ibus, NULL, NULL, NULL);
}

static void accept_text_focus(IBusImecoreEngine *engine) {
    ime_desktop_options_t next;
    if (ime_session_load_preferences(engine->session, &next) == IME_OK) {
        if (next.english != options.english || (!next.shift_switch && !next.ctrl_space_switch)) {
            g_direct = next.english;
        }
        options = next;
    }
    engine->focus = FOCUS_TEXT;
    if (direct_input(engine)) {
        enter_direct(engine);
        return;
    }
    ibus_engine_get_surrounding_text(IBUS_ENGINE(engine), NULL, NULL, NULL);
    refresh_context(engine);
    update_ui(engine);
}

static void ibus_imecore_engine_focus_out(IBusEngine *ibus) {
    IBusImecoreEngine *engine = (IBusImecoreEngine *)ibus;
    engine->focus_serial++;
    engine->pending_shift = 0;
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
    (void)x;
    (void)y;
    IBusImecoreEngine *engine = (IBusImecoreEngine *)ibus;
    // After implicit focus, the daemon can coalesce a real FocusIn for the
    // same widget. A fresh caret update also confirms the field is active.
    if (engine->focus == FOCUS_KEY_ONLY && (w > 0 || h > 0)) {
        accept_text_focus(engine);
    }
}

static void ibus_imecore_engine_reset(IBusEngine *ibus) {
    IBusImecoreEngine *engine = (IBusImecoreEngine *)ibus;
    if (engine->session != IME_INVALID_HANDLE) {
        ime_session_reset(engine->session);
    }
    update_ui(engine);
}

static void ibus_imecore_engine_page_up(IBusEngine *ibus) {
    IBusImecoreEngine *engine = (IBusImecoreEngine *)ibus;
    if (text_input_focused(engine) && !direct_input(engine) && session_composing(engine)) {
        ime_session_page_prev(engine->session);
        update_ui(engine);
    }
}

static void ibus_imecore_engine_page_down(IBusEngine *ibus) {
    IBusImecoreEngine *engine = (IBusImecoreEngine *)ibus;
    if (text_input_focused(engine) && !direct_input(engine) && session_composing(engine)) {
        ime_session_page_next(engine->session);
        update_ui(engine);
    }
}

static void ibus_imecore_engine_candidate_clicked(IBusEngine *ibus,
                                                 guint index,
                                                 guint button,
                                                 guint state) {
    (void)button;
    (void)state;
    IBusImecoreEngine *engine = (IBusImecoreEngine *)ibus;
    if (text_input_focused(engine) && !direct_input(engine) && engine->session != IME_INVALID_HANDLE) {
        select_on_page(engine, (int32_t)index);
    }
}

static void ibus_imecore_engine_set_surrounding_text(IBusEngine *ibus,
                                                    IBusText *text,
                                                    guint cursor_index,
                                                    guint anchor_pos) {
    (void)anchor_pos;
    IBusImecoreEngine *engine = (IBusImecoreEngine *)ibus;
    if (direct_input(engine)) {
        g_clear_pointer(&engine->preceding, g_free);
        enter_direct(engine);
        return;
    }
    if (engine->focus == FOCUS_NONE) {
        return;
    }
    take_surrounding(engine, text, cursor_index);
    if (engine->focus == FOCUS_KEY_ONLY) {
        accept_text_focus(engine);
    } else if (text_input_focused(engine)) {
        refresh_context(engine);
        update_ui(engine);
    }
}

static void ibus_imecore_engine_set_content_type(IBusEngine *ibus,
                                                guint purpose,
                                                guint hints) {
    IBusImecoreEngine *engine = (IBusImecoreEngine *)ibus;
    engine->pending_shift = 0;
    engine->purpose = purpose;
    engine->hints = hints;
    if (direct_input(engine)) {
        g_clear_pointer(&engine->preceding, g_free);
        enter_direct(engine);
        return;
    }
    refresh_context(engine);
    update_ui(engine);
}

static void ibus_imecore_engine_init(IBusImecoreEngine *engine) {
    engine->session = IME_INVALID_HANDLE;
    engine->preceding = NULL;
    engine->client = g_strdup("ibus");
    engine->purpose = IBUS_INPUT_PURPOSE_FREE_FORM;
    engine->hints = IBUS_INPUT_HINT_NONE;
    engine->pending_shift = 0;
    engine->focus = FOCUS_NONE;
    if (dict_ready()) {
        engine->session = ime_session_new(g_engine);
    }
}

static void ibus_imecore_engine_finalize(GObject *object) {
    IBusImecoreEngine *engine = (IBusImecoreEngine *)object;
    if (engine->session != IME_INVALID_HANDLE) {
        ime_session_free(engine->session);
        engine->session = IME_INVALID_HANDLE;
    }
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
    engine_class->candidate_clicked = ibus_imecore_engine_candidate_clicked;
    engine_class->set_surrounding_text = ibus_imecore_engine_set_surrounding_text;
    engine_class->set_content_type = ibus_imecore_engine_set_content_type;
    engine_class->focus_in_id = ibus_imecore_engine_focus_in_id;
    engine_class->focus_out_id = ibus_imecore_engine_focus_out_id;
    engine_class->set_cursor_location = ibus_imecore_engine_set_cursor_location;
    object_class->finalize = ibus_imecore_engine_finalize;
}
