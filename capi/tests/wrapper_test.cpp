#include "imecore_wrapper.hpp"

#include <cassert>
#include <cstdio>
#include <cstdlib>
#include <filesystem>
#include <fstream>
#include <iostream>
#include <string>
#include <thread>
#include <unistd.h>
#include <vector>

namespace {

bool file_exists(const char *path) {
    std::ifstream f(path);
    return f.good();
}

void test_cpp_raii_and_partial_session() {
    imecore::Config cfg = imecore::Config::defaults();
    assert(cfg.page_size == 9 && imecore::Config{}.page_size == 9);
    cfg.page_size = 5;
    assert(cfg.enable_fuzzy);
    assert(cfg.enable_typo_correction);
    assert(!cfg.prefer_correction);
    assert(cfg.enable_vmode);
    imecore::Engine eng(cfg);

    assert(imecore::Engine::abi_version() == IMECORE_ABI_VERSION);
    assert(!imecore::Engine::version().empty());

    eng.add_word("今天", "jin tian", 95.0);
    eng.add_word("天气", "tian qi", 92.0);
    eng.add_word("很好", "hen hao", 90.0);

    auto sess = eng.new_session();
    sess.set_context("com.example.editor", "");
    sess.set_input("jintiantianqi");

    auto st = sess.state();
    assert(st.composing);
    assert(!st.candidates.empty());

    // Find prefix candidate "今天" across pages using raw convert
    auto all = eng.convert("jintiantianqi");
    int32_t prefix_idx = -1;
    for (std::size_t i = 0; i < all.size(); ++i) {
        if (all[i].word == "今天") {
            prefix_idx = static_cast<int32_t>(i);
            break;
        }
    }
    assert(prefix_idx >= 0);

    auto r1 = sess.select(prefix_idx);
    assert(r1.handled && !r1.done);

    st = sess.state();
    assert(st.committed_prefix == "今天");
    assert(st.raw_keys == "tianqi");
    assert(!st.candidates.empty() && st.candidates[0].word == "天气");

    assert(sess.process_key(0xff50).handled); // Home
    assert(sess.state().cursor_bytes == static_cast<int32_t>(std::string("今天").size()));
    assert(sess.process_key(0xff57).handled); // End
    auto r2 = sess.select_on_page(0);
    assert(r2.handled && r2.done && r2.committed == "今天天气");
    assert(!sess.state().composing);

    sess.set_input("tianqi");
    const auto punct = sess.process_key('!');
    assert(punct.handled && punct.done && punct.committed == "天气！");

    // Move semantics & session mode/private/correction helpers
    imecore::Session moved = std::move(sess);
    assert(!sess.valid() && moved.valid());
    moved.set_modes(true, true, true);
    const auto modes = moved.modes();
    assert(modes.full_width && modes.ascii_punct && modes.traditional);
    moved.set_modes(false, false, false);
    moved.set_private(true);
    moved.set_app_id("com.example.terminal");
    moved.set_input("tianqi");
    assert(moved.commit_raw() == "tianqi");

    // Error propagation check
    bool threw = false;
    try {
        eng.load_bigram("/nonexistent/bigram.bin");
    } catch (const imecore::Error &e) {
        threw = (e.status() == IME_ERR_IO);
    }
    assert(threw);

    // Session queries after explicit Engine::close() must never SIGSEGV
    moved.set_input("jintian");
    const auto before_close = moved.state();
    assert(!before_close.candidates.empty() && before_close.candidates[0].word == "今天");
    eng.close();
    assert(!eng.valid());
    const auto after_close = moved.state();
    assert(!after_close.candidates.empty() && after_close.candidates[0].word == "今天");
    moved.set_input("tianqi");
    moved.reset();
    moved.close();
}

void test_cpp_real_dicts_multithreaded() {
    if (!file_exists("dicts/imecore_dict.bin")) {
        std::cout << "[C++ wrapper_test] dicts/imecore_dict.bin not found, skipping real-dict check\n";
        return;
    }

    imecore::Engine eng;
    const int32_t count = eng.load_data_dir("dicts");
    assert(count >= 2000000);
    const auto stats = eng.stats();
    assert(stats.has_sys_dict);

    // Concurrent multi-thread sessions sharing one Engine
    const std::vector<std::pair<std::string, std::string>> queries = {
        {"nihao", "你好"},
        {"beijingdaxue", "北京大学"},
        {"tianqiyubao", "天气预报"},
        {"rengongzhineng", "人工智能"},
        {"jintiantianqihenhao", "今天天气很好"},
    };

    std::vector<std::thread> threads;
    for (int t = 0; t < 4; ++t) {
        threads.emplace_back([&eng, &queries, t]() {
            auto sess = eng.new_session();
            for (int iter = 0; iter < 20; ++iter) {
                const auto &q = queries[(static_cast<std::size_t>(t + iter)) % queries.size()];
                sess.set_input(q.first);
                const auto st = sess.state();
                assert(st.composing && !st.candidates.empty());
                assert(st.candidates[0].word == q.second);
                sess.reset();
            }
        });
    }
    for (auto &th : threads) {
        th.join();
    }

    // v-mode radical & stroke queries via C++17 wrapper
    if (file_exists("dicts/imecore_radical.bin")) {
        assert(eng.load_radical_dict("dicts/imecore_radical.bin") >= 40000);
        auto vsess = eng.new_session();
        vsess.set_private(true);

        vsess.set_input("vhuohuohuo");
        auto vst = vsess.state();
        assert(!vst.candidates.empty() && vst.candidates[0].word == "焱");
        assert(vsess.candidate_reading(0) == "yàn");
        assert(vsess.aux_hint().find("拆字") != std::string::npos);
        auto commit1 = vsess.select_on_page(0);
        assert(commit1.handled && commit1.done && commit1.committed == "焱");

        vsess.set_input("vszszh");
        vst = vsess.state();
        assert(!vst.candidates.empty() && vst.candidates[0].word == "凹");
        assert(vsess.candidate_reading(0) == "āo");
        assert(vsess.aux_hint().find("笔画") != std::string::npos);
        auto commit2 = vsess.select_on_page(0);
        assert(commit2.handled && commit2.done && commit2.committed == "凹");

        eng.set_vmode(false);
        vsess.set_input("vhuohuohuo");
        assert(vsess.candidate_reading(0).empty());
        eng.set_vmode(true);
    }

    // Live custom.dict.yaml hot-reload add -> modify -> delete-all cycle via C++17 wrapper
    const char *prev_xdg = std::getenv("XDG_CONFIG_HOME");
    const std::string saved_xdg = prev_xdg != nullptr ? std::string(prev_xdg) : std::string();
    const bool had_xdg = (prev_xdg != nullptr);

    const auto tmp_xdg = std::filesystem::temp_directory_path() /
                         ("imecore_cpp_xdg_" + std::to_string(::getpid()));
    const auto cfg_dir = tmp_xdg / "imecore";
    const auto yaml_file = cfg_dir / "custom.dict.yaml";
    std::filesystem::create_directories(cfg_dir);
    ::setenv("XDG_CONFIG_HOME", tmp_xdg.c_str(), 1);

    {
        std::ofstream out(yaml_file, std::ios::binary | std::ios::trunc);
        out << "穹妹专测词\tqiong mei zhuan ce ci\t5000000\n";
    }
    assert(eng.reload_custom_dict() == 1);
    auto c1 = eng.convert("qiongmeizhuanceci");
    assert(!c1.empty() && c1[0].word == "穹妹专测词");

    {
        std::ofstream out(yaml_file, std::ios::binary | std::ios::trunc);
        out << "穗音热载词\tsui yin re zai ci\t5000000\n";
    }
    assert(eng.reload_custom_dict() == 1);
    for (const auto &cand : eng.convert("qiongmeizhuanceci")) {
        assert(cand.word != "穹妹专测词");
    }
    auto c2 = eng.convert("suiyinrezaici");
    assert(!c2.empty() && c2[0].word == "穗音热载词");

    std::filesystem::remove(yaml_file);
    assert(eng.reload_custom_dict() == 0);
    for (const auto &cand : eng.convert("suiyinrezaici")) {
        assert(cand.word != "穗音热载词");
    }

    if (had_xdg) {
        ::setenv("XDG_CONFIG_HOME", saved_xdg.c_str(), 1);
    } else {
        ::unsetenv("XDG_CONFIG_HOME");
    }
    std::error_code ec;
    std::filesystem::remove_all(tmp_xdg, ec);
}

void test_cpp_japanese_fixture() {
    if (!file_exists("capi/tests/fixtures/ja-synthetic/manifest.json")) {
        std::cout << "[C++ wrapper_test] Japanese synthetic fixture not found, skipping\n";
        return;
    }
    imecore::Engine eng;
    bool unavailable = false;
    try {
        (void)eng.new_session(IME_LANGUAGE_JA);
    } catch (const imecore::Error &e) {
        unavailable = (e.status() == IME_ERR_INVALID_HANDLE);
    }
    assert(unavailable);

    eng.load_japanese("capi/tests/fixtures/ja-synthetic");
    auto sess = eng.new_japanese_session();
    for (char ch : std::string("nihongo")) {
        const auto r = sess.process_key(static_cast<uint32_t>(static_cast<unsigned char>(ch)));
        assert(r.handled && !r.done);
    }
    auto page = sess.ja_page(true);
    assert(page.state.raw_keys == "nihongo");
    assert(page.state.preedit == "にほんご");
    assert(!page.state.candidates.empty());
    assert(page.state.candidates[0].word == "日本語");
    assert(page.state.candidates[0].pinyin.empty());
    assert(page.cursor_bytes == 12);
    assert(!page.details.empty());
    assert(page.details.size() == page.state.candidates.size());
    assert(page.details[0].reading == "にほんご");
    assert(page.details[0].has_cost);
    assert(page.details[0].segment_count == 1);
    assert(!page.details[0].unlisted);

    const auto space = sess.process_key(' ');
    assert(space.handled && !space.done);
    auto converted = sess.ja_page();
    assert(converted.state.preedit == "日本語");
    assert(converted.details.empty());
    const auto enter = sess.process_key(0xff0d);
    assert(enter.done && enter.committed == "日本語");
    assert(!sess.state().composing);

    // The session holds its own runtime after the engine is closed.
    eng.close();
    assert(!eng.valid());
    assert(sess.process_key('h').handled);
    const auto after_close = sess.ja_page();
    assert(after_close.state.preedit == "h");
    sess.close();

    imecore::Engine zh_engine;
    auto zh_session = zh_engine.new_session();
    bool wrong_language = false;
    try {
        (void)zh_session.ja_page();
    } catch (const imecore::Error &e) {
        wrong_language = (e.status() == IME_ERR_INVALID_ARG);
    }
    assert(wrong_language);
}

} // namespace

int main() {
    test_cpp_raii_and_partial_session();
    test_cpp_real_dicts_multithreaded();
    test_cpp_japanese_fixture();
    std::cout << "C++17 wrapper_test PASSED (ABI v" << imecore::Engine::abi_version()
              << ", imecore " << imecore::Engine::version() << ")\n";
    return 0;
}
