#include "imecore.h"

#include <assert.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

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

int main(void) {
    test_metadata_and_errors();
    test_synthetic_session_and_userdict();
    test_session_after_engine_free();
    test_prebuilt_dicts();
    printf("C11 ABI smoke_test PASSED (ABI v%u, imecore %s)\n", ime_abi_version(), ime_version());
    return 0;
}
