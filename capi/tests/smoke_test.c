#define _POSIX_C_SOURCE 200809L
#include "imecore.h"

#include <assert.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/stat.h>
#include <unistd.h>

_Static_assert(sizeof(ime_config_t) == 12, "ime_config_t must keep its v1 three-int32 layout");

static void test_metadata_and_errors(void) {
    assert(ime_abi_version() == IMECORE_ABI_VERSION);
    const char *ver = ime_version();
    assert(ver != NULL && strlen(ver) > 0);
    ime_config_t defaults = ime_config_default();
    assert(defaults.page_size == 9);
    assert(defaults.max_candidates == 20);
    assert(defaults.enable_fuzzy == 1);
    assert(ime_engine_set_correction(IME_INVALID_HANDLE, 1, 0) == IME_ERR_INVALID_HANDLE);
    assert(ime_engine_set_vmode(IME_INVALID_HANDLE, 1) == IME_ERR_INVALID_HANDLE);
    assert(ime_engine_load_radical_dict(IME_INVALID_HANDLE, "x", NULL) == IME_ERR_INVALID_HANDLE);
    assert(ime_engine_reload_custom_dict(IME_INVALID_HANDLE, NULL) == IME_ERR_INVALID_HANDLE);
    char *str_out = NULL;
    assert(ime_session_get_aux_hint(IME_INVALID_HANDLE, &str_out) == IME_ERR_INVALID_HANDLE);
    assert(ime_session_get_aux_hint(1, NULL) == IME_ERR_INVALID_ARG);
    assert(ime_session_candidate_reading(IME_INVALID_HANDLE, 0, &str_out) == IME_ERR_INVALID_HANDLE);
    assert(ime_session_candidate_reading(1, 0, NULL) == IME_ERR_INVALID_ARG);

    /* Invalid handle and NULL argument checks */
    assert(ime_engine_free(IME_INVALID_HANDLE) == IME_ERR_INVALID_HANDLE);
    assert(ime_session_free(999999) == IME_ERR_INVALID_HANDLE);
    assert(ime_session_new(IME_INVALID_HANDLE) == IME_INVALID_HANDLE);

    char err_buf[128] = {0};
    size_t err_len = ime_last_error(err_buf, sizeof(err_buf));
    assert(err_len > 0 && strlen(err_buf) > 0);
    /* Huge cap (SIZE_MAX) must not overflow or crash */
    size_t err_len2 = ime_last_error(err_buf, (size_t)-1);
    assert(err_len2 == err_len && strlen(err_buf) == err_len);

    /* Output structs must be zeroed on error */
    ime_candidate_list_t bad_list;
    bad_list.items = (ime_candidate_t *)(uintptr_t)0x1;
    bad_list.count = 99;
    assert(ime_engine_convert(IME_INVALID_HANDLE, "nihao", NULL, &bad_list) == IME_ERR_INVALID_HANDLE);
    assert(bad_list.items == NULL && bad_list.count == 0);

    ime_engine_t eng = ime_engine_new(NULL);
    assert(eng != IME_INVALID_HANDLE);
    assert(ime_engine_load_bigram(eng, NULL) == IME_ERR_INVALID_ARG);
    assert(ime_engine_load_bigram(eng, "/nonexistent/path/bigram.bin") == IME_ERR_IO);
    assert(ime_engine_free(eng) == IME_OK);
    /* Double-free must not crash */
    assert(ime_engine_free(eng) == IME_ERR_INVALID_HANDLE);
}

static void test_synthetic_session_and_userdict(void) {
    ime_config_t cfg = ime_config_default();
    cfg.page_size = 3;
    ime_engine_t eng = ime_engine_new(&cfg);
    assert(eng != IME_INVALID_HANDLE);

    assert(ime_engine_add_word(eng, "今天", "jin tian", 95.0, IME_SRC_SYS) == IME_OK);
    assert(ime_engine_add_word(eng, "天气", "tian qi", 92.0, IME_SRC_SYS) == IME_OK);
    assert(ime_engine_add_word(eng, "你好", "ni hao", 98.0, IME_SRC_SYS) == IME_OK);
    assert(ime_engine_add_word(eng, "您好", "ni hao", 90.0, IME_SRC_SYS) == IME_OK);
    assert(ime_engine_add_word(eng, "拟好", "ni hao", 70.0, IME_SRC_SYS) == IME_OK);
    assert(ime_engine_add_word(eng, "倪好", "ni hao", 60.0, IME_SRC_SYS) == IME_OK);

    ime_engine_stats_t stats = {0};
    assert(ime_engine_get_stats(eng, &stats) == IME_OK);
    assert(stats.dict_entries == 6);

    /* Stateless convert */
    ime_candidate_list_t list = {0};
    assert(ime_engine_convert(eng, "nihao", NULL, &list) == IME_OK);
    assert(list.count >= 4);
    assert(strcmp(list.items[0].word, "你好") == 0);
    ime_free_candidates(&list);
    assert(list.items == NULL && list.count == 0);

    /* Stateful session: push keys, paginate, select */
    ime_session_t sess = ime_session_new(eng);
    assert(sess != IME_INVALID_HANDLE);
    assert(ime_session_set_context(sess, "com.example.editor", "今天天气很好") == IME_OK);
    assert(ime_session_push_key(sess, '1') == 0);
    const char *keys = "nihao";
    for (size_t i = 0; keys[i] != '\0'; i++) {
        assert(ime_session_push_key(sess, keys[i]) == 1);
    }

    ime_session_state_t st = {0};
    assert(ime_session_get_state(sess, &st) == IME_OK);
    assert(st.composing == 1);
    assert(strcmp(st.raw_keys, "nihao") == 0);
    assert(strcmp(st.preedit, "ni'hao") == 0);
    assert(st.page == 0 && st.total_pages >= 2 && st.candidate_count == 3);
    assert(strcmp(st.candidates[0].word, "你好") == 0);
    ime_free_session_state(&st);

    assert(ime_session_page_next(sess) == 1);
    assert(ime_session_get_state(sess, &st) == IME_OK);
    assert(st.page == 1 && st.candidate_count >= 1);
    ime_free_session_state(&st);

    assert(ime_session_page_prev(sess) == 1);
    ime_select_result_t sel = {0};
    assert(ime_session_select_on_page(sess, 1, &sel) == IME_OK); /* 您好 */
    assert(sel.handled == 1 && sel.done == 1 && sel.committed != NULL);
    assert(strcmp(sel.committed, "您好") == 0);
    ime_free_select_result(&sel);

    /* The extended snapshot returns positions without extending the v1 struct. */
    int32_t cursor = -1, highlighted = -1;
    assert(ime_session_set_input(sess, "niho") == IME_OK);
    assert(ime_session_process_key(sess, 0xff51, 0, 0, &sel) == IME_OK && sel.handled);
    ime_free_select_result(&sel);
    assert(ime_session_process_key(sess, 'a', 0, 0, &sel) == IME_OK && sel.handled);
    ime_free_select_result(&sel);
    assert(ime_session_process_key(sess, 0xff54, 0, 0, &sel) == IME_OK && sel.handled);
    ime_free_select_result(&sel);
    assert(ime_session_get_state_with_cursor(sess, &st, &cursor, &highlighted) == IME_OK);
    assert(cursor == 5 && highlighted == 1 && strcmp(st.raw_keys, "nihao") == 0);
    ime_free_session_state(&st);
    assert(ime_session_process_key(sess, ' ', 0, 0, NULL) == IME_ERR_INVALID_ARG);
    assert(ime_session_process_key(IME_INVALID_HANDLE, 'a', 0, 0, &sel) == IME_ERR_INVALID_HANDLE);
    assert(ime_session_reset(sess) == IME_OK);

    /* Save & reload userdict */
    const char *tmp_path = "/tmp/imecore_c_smoke_userdict.tsv";
    assert(ime_engine_save_user_dict(eng, tmp_path) == IME_OK);

    ime_engine_t eng2 = ime_engine_new(&cfg);
    assert(ime_engine_add_word(eng2, "你好", "ni hao", 98.0, IME_SRC_SYS) == IME_OK);
    int32_t loaded_user = 0;
    assert(ime_engine_load_user_dict(eng2, tmp_path, &loaded_user) == IME_OK);
    assert(loaded_user >= 1);

    assert(ime_engine_convert(eng2, "nihao", NULL, &list) == IME_OK);
    assert(list.count >= 1 && strcmp(list.items[0].word, "您好") == 0 && list.items[0].src == IME_SRC_USER);
    ime_free_candidates(&list);

    /* A managed writer must persist even if freed before its first tick. */
    ime_engine_t writer = ime_engine_new(&cfg);
    assert(ime_engine_set_user_capacity(writer, 0) == IME_ERR_INVALID_ARG);
    assert(ime_engine_set_user_capacity(writer, 5) == IME_OK);
    assert(ime_engine_open_user_dict(writer, tmp_path, 0) == IME_ERR_INVALID_ARG);
    assert(ime_engine_open_user_dict(writer, tmp_path, 30) == IME_OK);
    ime_session_t edit = ime_session_new(writer);
    assert(ime_session_set_input(edit, "nihao") == IME_OK);
    assert(ime_session_process_key(edit, 0xff52, 0, 1, &sel) == IME_OK && sel.handled && !sel.done);
    ime_free_select_result(&sel);
    assert(ime_session_candidate_pinned(edit, 0) == 1);
    assert(ime_session_free(edit) == IME_OK);
    assert(ime_engine_free(writer) == IME_OK);

    writer = ime_engine_new(&cfg);
    assert(ime_engine_open_user_dict(writer, tmp_path, 30) == IME_OK);
    edit = ime_session_new(writer);
    assert(ime_session_set_input(edit, "nihao") == IME_OK);
    assert(ime_session_candidate_pinned(edit, 0) == 1);
    assert(ime_session_candidate_pinned(edit, -1) == 0);
    assert(ime_session_free(edit) == IME_OK);
    assert(ime_engine_free(writer) == IME_OK);
    remove("/tmp/imecore_c_smoke_userdict.tsv.lock");
    remove(tmp_path);

    /* Modes, private incognito flag, NULL preceding_text, and correction query */
    assert(ime_session_get_modes(IME_INVALID_HANDLE, NULL, NULL, NULL) == IME_ERR_INVALID_HANDLE);
    assert(ime_session_set_modes(IME_INVALID_HANDLE, 0, 0, 0) == IME_ERR_INVALID_HANDLE);
    assert(ime_session_set_private(IME_INVALID_HANDLE, 1) == IME_ERR_INVALID_HANDLE);
    assert(ime_session_candidate_corrected(IME_INVALID_HANDLE, 0) == 0);

    int32_t fw = -1, ap = -1, trad = -1;
    assert(ime_session_get_modes(sess, &fw, &ap, &trad) == IME_OK);
    assert(fw == 0 && ap == 0 && trad == 0);
    assert(ime_session_set_modes(sess, 1, 1, 1) == IME_OK);
    assert(ime_session_get_modes(sess, &fw, &ap, &trad) == IME_OK);
    assert(fw == 1 && ap == 1 && trad == 1);
    assert(ime_session_set_modes(sess, 0, 0, 0) == IME_OK);

    ime_engine_t priv_eng = ime_engine_new(&cfg);
    assert(ime_engine_add_word(priv_eng, "你好", "ni hao", 98.0, IME_SRC_SYS) == IME_OK);
    ime_session_t priv_sess = ime_session_new(priv_eng);
    assert(ime_session_set_private(priv_sess, 1) == IME_OK);
    assert(ime_session_set_input(priv_sess, "nihoa") == IME_OK);
    assert(ime_session_get_state(priv_sess, &st) == IME_OK);
    int found_corrected = 0;
    for (size_t i = 0; i < st.candidate_count; i++) {
        if (strcmp(st.candidates[i].word, "你好") == 0 && ime_session_candidate_corrected(priv_sess, (int32_t)i) == 1) {
            found_corrected = 1;
            assert(ime_session_select_on_page(priv_sess, (int32_t)i, &sel) == IME_OK);
            ime_free_select_result(&sel);
            break;
        }
    }
    ime_free_session_state(&st);
    assert(found_corrected == 1);
    assert(ime_session_set_context(priv_sess, "terminal", NULL) == IME_OK);
    assert(ime_engine_get_stats(priv_eng, &stats) == IME_OK);
    assert(stats.user_words == 0);
    assert(ime_session_free(priv_sess) == IME_OK);
    assert(ime_engine_free(priv_eng) == IME_OK);

    assert(ime_session_free(sess) == IME_OK);
    assert(ime_engine_free(eng2) == IME_OK);
    assert(ime_engine_free(eng) == IME_OK);
}

static void test_prebuilt_dicts(void) {
    FILE *f = fopen("dicts/imecore_dict.bin", "rb");
    if (!f) {
        printf("[C smoke] dicts/imecore_dict.bin not found, skipping prebuilt pack check\n");
        return;
    }
    fclose(f);

    ime_engine_t eng = ime_engine_new(NULL);
    assert(eng != IME_INVALID_HANDLE);
    int32_t count = 0;
    assert(ime_engine_load_data_dir(eng, "dicts", &count) == IME_OK);
    assert(count >= 2000000);

    const char *cases[][2] = {
        {"nihao", "你好"},
        {"beijingdaxue", "北京大学"},
        {"rengongzhineng", "人工智能"},
        {"jintiantianqihenhao", "今天天气很好"},
        {"zhongguorenmin", "中国人民"},
    };
    for (size_t i = 0; i < sizeof(cases) / sizeof(cases[0]); i++) {
        ime_candidate_list_t list = {0};
        assert(ime_engine_convert(eng, cases[i][0], NULL, &list) == IME_OK);
        assert(list.count > 0 && strcmp(list.items[0].word, cases[i][1]) == 0);
        ime_free_candidates(&list);
    }

    /* v-mode radical & stroke queries, tone readings, aux hints, and pure-Hanzi commit */
    FILE *rf = fopen("dicts/imecore_radical.bin", "rb");
    if (rf) {
        fclose(rf);
        int32_t rad_count = 0;
        assert(ime_engine_load_radical_dict(eng, NULL, &rad_count) == IME_ERR_INVALID_ARG);
        assert(ime_engine_load_radical_dict(eng, "dicts/imecore_radical.bin", &rad_count) == IME_OK);
        assert(rad_count >= 40000);

        ime_session_t vsess = ime_session_new(eng);
        assert(vsess != IME_INVALID_HANDLE);
        assert(ime_session_set_private(vsess, 1) == IME_OK);

        /* 1) Component decomposition: vhuohuohuo -> 焱 (yàn), aux hint contains "拆字", commit is pure "焱" */
        assert(ime_session_set_input(vsess, "vhuohuohuo") == IME_OK);
        ime_session_state_t vst = {0};
        assert(ime_session_get_state(vsess, &vst) == IME_OK);
        assert(vst.candidate_count > 0 && strcmp(vst.candidates[0].word, "焱") == 0);
        ime_free_session_state(&vst);

        char *reading = NULL;
        assert(ime_session_candidate_reading(vsess, 0, &reading) == IME_OK);
        assert(reading != NULL && strcmp(reading, "yàn") == 0);
        ime_free_string(reading);

        char *hint = NULL;
        assert(ime_session_get_aux_hint(vsess, &hint) == IME_OK);
        assert(hint != NULL && strstr(hint, "拆字") != NULL);
        ime_free_string(hint);

        ime_select_result_t vsel = {0};
        assert(ime_session_select_on_page(vsess, 0, &vsel) == IME_OK);
        assert(vsel.handled == 1 && vsel.done == 1 && vsel.committed != NULL);
        assert(strcmp(vsel.committed, "焱") == 0);
        ime_free_select_result(&vsel);

        /* 2) Stroke lookup: vszszh -> 凹 (āo), aux hint contains "笔画", commit is pure "凹" */
        assert(ime_session_set_input(vsess, "vszszh") == IME_OK);
        assert(ime_session_get_state(vsess, &vst) == IME_OK);
        assert(vst.candidate_count > 0 && strcmp(vst.candidates[0].word, "凹") == 0);
        ime_free_session_state(&vst);

        reading = NULL;
        assert(ime_session_candidate_reading(vsess, 0, &reading) == IME_OK);
        assert(reading != NULL && strcmp(reading, "āo") == 0);
        ime_free_string(reading);

        hint = NULL;
        assert(ime_session_get_aux_hint(vsess, &hint) == IME_OK);
        assert(hint != NULL && strstr(hint, "笔画") != NULL);
        ime_free_string(hint);

        assert(ime_session_select_on_page(vsess, 0, &vsel) == IME_OK);
        assert(vsel.handled == 1 && vsel.done == 1 && vsel.committed != NULL && strcmp(vsel.committed, "凹") == 0);
        ime_free_select_result(&vsel);

        /* 3) Normal Pinyin candidate reading is NULL, and disabling v-mode suppresses v-mode */
        assert(ime_session_set_input(vsess, "nihao") == IME_OK);
        reading = (char *)(uintptr_t)0x1;
        assert(ime_session_candidate_reading(vsess, 0, &reading) == IME_OK);
        assert(reading == NULL);

        assert(ime_engine_set_vmode(eng, 0) == IME_OK);
        assert(ime_session_set_input(vsess, "vhuohuohuo") == IME_OK);
        assert(ime_session_candidate_reading(vsess, 0, &reading) == IME_OK && reading == NULL);
        assert(ime_engine_set_vmode(eng, 1) == IME_OK);
        assert(ime_session_free(vsess) == IME_OK);
    }

    /* Live custom.dict.yaml hot-reload add -> modify -> delete-all cycle */
    char tmp_tpl[] = "/tmp/imecore_c_xdg_XXXXXX";
    char *xdg_dir = mkdtemp(tmp_tpl);
    assert(xdg_dir != NULL);
    const char *prev_xdg = getenv("XDG_CONFIG_HOME");
    char *saved_xdg = prev_xdg ? strdup(prev_xdg) : NULL;
    assert(setenv("XDG_CONFIG_HOME", xdg_dir, 1) == 0);

    char cfg_subdir[256];
    char yaml_path[300];
    snprintf(cfg_subdir, sizeof(cfg_subdir), "%s/imecore", xdg_dir);
    snprintf(yaml_path, sizeof(yaml_path), "%s/custom.dict.yaml", cfg_subdir);
    assert(mkdir(cfg_subdir, 0700) == 0);

    /* Add custom entry */
    FILE *yf = fopen(yaml_path, "wb");
    assert(yf != NULL);
    fputs("穹妹专测词\tqiong mei zhuan ce ci\t5000000\n", yf);
    fclose(yf);

    int32_t custom_cnt = 0;
    assert(ime_engine_reload_custom_dict(eng, &custom_cnt) == IME_OK && custom_cnt == 1);
    ime_candidate_list_t clist = {0};
    assert(ime_engine_convert(eng, "qiongmeizhuanceci", NULL, &clist) == IME_OK);
    assert(clist.count > 0 && strcmp(clist.items[0].word, "穹妹专测词") == 0);
    ime_free_candidates(&clist);

    /* Modify custom entry */
    yf = fopen(yaml_path, "wb");
    assert(yf != NULL);
    fputs("穗音热载词\tsui yin re zai ci\t5000000\n", yf);
    fclose(yf);
    assert(ime_engine_reload_custom_dict(eng, &custom_cnt) == IME_OK && custom_cnt == 1);
    assert(ime_engine_convert(eng, "qiongmeizhuanceci", NULL, &clist) == IME_OK);
    for (size_t i = 0; i < clist.count; i++) {
        assert(strcmp(clist.items[i].word, "穹妹专测词") != 0);
    }
    ime_free_candidates(&clist);
    assert(ime_engine_convert(eng, "suiyinrezaici", NULL, &clist) == IME_OK);
    assert(clist.count > 0 && strcmp(clist.items[0].word, "穗音热载词") == 0);
    ime_free_candidates(&clist);

    /* Delete all (remove file) */
    assert(remove(yaml_path) == 0);
    assert(ime_engine_reload_custom_dict(eng, &custom_cnt) == IME_OK && custom_cnt == 0);
    assert(ime_engine_convert(eng, "suiyinrezaici", NULL, &clist) == IME_OK);
    for (size_t i = 0; i < clist.count; i++) {
        assert(strcmp(clist.items[i].word, "穗音热载词") != 0);
    }
    ime_free_candidates(&clist);

    if (saved_xdg) {
        setenv("XDG_CONFIG_HOME", saved_xdg, 1);
        free(saved_xdg);
    } else {
        unsetenv("XDG_CONFIG_HOME");
    }
    rmdir(cfg_subdir);
    rmdir(xdg_dir);

    assert(ime_engine_free(eng) == IME_OK);
}

static void test_session_after_engine_free(void) {
    ime_config_t cfg = ime_config_default();
    ime_engine_t eng = ime_engine_new(&cfg);
    assert(eng != IME_INVALID_HANDLE);
    assert(ime_engine_add_word(eng, "你好", "ni hao", 98.0, IME_SRC_SYS) == IME_OK);

    ime_session_t sess = ime_session_new(eng);
    assert(sess != IME_INVALID_HANDLE);
    assert(ime_session_set_input(sess, "nihao") == IME_OK);

    ime_session_state_t st = {0};
    assert(ime_session_get_state(sess, &st) == IME_OK);
    assert(st.candidate_count >= 1 && strcmp(st.candidates[0].word, "你好") == 0);
    ime_free_session_state(&st);

    /* Freeing the engine before the session must close/unmap cleanly without
     * leaving dangling candidate pointers or crashing subsequent session calls. */
    assert(ime_engine_free(eng) == IME_OK);

    assert(ime_session_get_state(sess, &st) == IME_OK);
    assert(st.candidate_count >= 1 && strcmp(st.candidates[0].word, "你好") == 0);
    ime_free_session_state(&st);

    ime_select_result_t sel = {0};
    assert(ime_session_set_context(sess, "editor", "今天") == IME_OK);
    assert(ime_session_set_input(sess, "zhongguo") == IME_OK);
    assert(ime_session_process_key(sess, 'a', 0, 0, &sel) == IME_OK);
    ime_free_select_result(&sel);
    assert(ime_session_reset(sess) == IME_OK);
    assert(ime_session_free(sess) == IME_OK);
}

static void test_japanese_capi_fixture(void) {
    FILE *f = fopen("capi/tests/fixtures/ja-synthetic/manifest.json", "rb");
    if (f == NULL) {
        printf("[C smoke] capi/tests/fixtures/ja-synthetic not found, skipping Japanese pack check\n");
        return;
    }
    fclose(f);

    ime_engine_t eng = ime_engine_new(NULL);
    assert(eng != IME_INVALID_HANDLE);
    assert(ime_session_new_language(eng, IME_LANGUAGE_JA) == IME_INVALID_HANDLE);
    assert(ime_engine_load_japanese(eng, NULL) == IME_ERR_INVALID_ARG);
    assert(ime_engine_load_japanese(eng, "capi/tests/fixtures/ja-synthetic") == IME_OK);

    ime_session_t sess = ime_session_new_language(eng, IME_LANGUAGE_JA);
    assert(sess != IME_INVALID_HANDLE);
    const char *keys = "nihongo";
    for (size_t i = 0; keys[i] != '\0'; i++) {
        ime_select_result_t r = {0};
        assert(ime_session_process_key(sess, (uint32_t)(unsigned char)keys[i], 0, 0, &r) == IME_OK);
        assert(r.handled != 0 && r.done == 0);
        ime_free_select_result(&r);
    }

    ime_ja_page_v1_t page = {0};
    assert(ime_session_get_ja_page_v1(sess, 1, &page) == IME_OK);
    assert(strcmp(page.state.raw_keys, "nihongo") == 0);
    assert(strcmp(page.state.preedit, "にほんご") == 0);
    assert(page.state.composing != 0);
    assert(page.state.candidate_count > 0);
    assert(page.state.candidate_count == page.detail_count);
    assert(strcmp(page.state.candidates[0].word, "日本語") == 0);
    assert(page.state.candidates[0].pinyin != NULL);
    assert(page.state.candidates[0].pinyin[0] == '\0');
    assert(page.state.candidates[0].is_full == 1);
    assert(page.state.candidates[0].is_aligned == 1);
    assert(page.state.candidates[0].consumed_chars == 7);
    assert(page.details[0].has_cost == 1);
    assert(page.details[0].segment_count == 1);
    assert(strcmp(page.details[0].reading, "にほんご") == 0);
    assert(page.cursor_bytes == (int32_t)strlen("にほんご"));
    ime_free_ja_page_v1(&page);
    assert(page.state.preedit == NULL && page.details == NULL);

    ime_select_result_t sel = {0};
    assert(ime_session_process_key(sess, ' ', 0, 0, &sel) == IME_OK);
    assert(sel.handled != 0 && sel.done == 0);
    ime_free_select_result(&sel);
    assert(ime_session_get_ja_page_v1(sess, 0, &page) == IME_OK);
    assert(page.details == NULL && page.detail_count == 0);
    assert(strcmp(page.state.preedit, "日本語") == 0);
    assert(page.cursor_bytes == (int32_t)strlen("日本語"));
    ime_free_ja_page_v1(&page);
    assert(ime_session_process_key(sess, 0xFF0D, 0, 0, &sel) == IME_OK);
    assert(sel.done != 0 && sel.committed != NULL);
    assert(strcmp(sel.committed, "日本語") == 0);
    ime_free_select_result(&sel);

    ime_session_state_t st = {0};
    assert(ime_session_get_state(sess, &st) == IME_OK);
    ime_free_session_state(&st);
    assert(st.candidates == NULL && st.candidate_count == 0);
    assert(ime_session_set_page_size(sess, 10) == IME_ERR_INVALID_ARG);
    char *reading = NULL;
    assert(ime_session_candidate_reading(sess, 0, &reading) == IME_OK && reading == NULL);
    assert(ime_session_get_ja_page_v1(sess, 0, NULL) == IME_ERR_INVALID_ARG);

    ime_session_t zh = ime_session_new(eng);
    assert(zh != IME_INVALID_HANDLE);
    ime_ja_page_v1_t bad = {0};
    assert(ime_session_get_ja_page_v1(zh, 0, &bad) == IME_ERR_INVALID_ARG);
    ime_free_ja_page_v1(&bad);
    ime_session_free(zh);

    /* A returned page owns its memory and stays valid after session_free. */
    assert(ime_session_get_ja_page_v1(sess, 0, &page) == IME_OK);
    assert(ime_session_free(sess) == IME_OK);
    assert(page.state.preedit != NULL);
    ime_free_ja_page_v1(&page);
    assert(ime_session_get_ja_page_v1(sess, 0, &page) == IME_ERR_INVALID_HANDLE);
    assert(ime_engine_free(eng) == IME_OK);
}

int main(void) {
    test_metadata_and_errors();
    test_synthetic_session_and_userdict();
    test_session_after_engine_free();
    test_prebuilt_dicts();
    test_japanese_capi_fixture();
    printf("C11 ABI smoke_test PASSED (ABI v%u, imecore %s)\n", ime_abi_version(), ime_version());
    return 0;
}
