#include "imecore_wrapper.hpp"

#include <cassert>
#include <chrono>
#include <filesystem>
#include <iostream>
#include <string>

int main(int argc, char **argv) {
    if (argc < 2) {
        std::cerr << "usage: sdk_verify <dicts_dir> [ja_dicts_dir]\n";
        return 2;
    }
    const std::string dicts_dir = argv[1];
    std::string ja_dicts_dir;
    if (argc >= 3) {
        ja_dicts_dir = argv[2];
    } else {
        const auto candidate = std::filesystem::path(dicts_dir) / "ja";
        if (std::filesystem::is_regular_file(candidate / "manifest.json")) {
            ja_dicts_dir = candidate.string();
        }
    }

    assert(imecore::Engine::abi_version() == IMECORE_ABI_VERSION);
    const std::string ver = imecore::Engine::version();
    assert(!ver.empty());

    imecore::Engine eng;
    const auto t0 = std::chrono::steady_clock::now();
    const int32_t entries = eng.load_data_dir(dicts_dir);
    const auto t1 = std::chrono::steady_clock::now();
    const double load_ms = std::chrono::duration<double, std::milli>(t1 - t0).count();
    assert(entries >= 2000000);

    const auto tmp_user_dir = std::filesystem::temp_directory_path() /
                              ("imecore_sdk_verify_" + std::to_string(
                                  std::chrono::steady_clock::now().time_since_epoch().count()));
    const auto user_dict = (tmp_user_dir / "ime" / "user.dict").string();
    eng.open_user_dict(user_dict, 30);

    auto sess = eng.new_session();

    sess.set_input("nihao");
    auto st = sess.state();
    assert(st.composing && !st.candidates.empty() && st.candidates[0].word == "\xe4\xbd\xa0\xe5\xa5\xbd");
    auto sel = sess.select_on_page(0);
    assert(sel.handled && sel.done && sel.committed == "\xe4\xbd\xa0\xe5\xa5\xbd");

    auto cands = eng.convert("beijingdaxue");
    assert(!cands.empty() && cands[0].word == "\xe5\x8c\x97\xe4\xba\xac\xe5\xa4\xa7\xe5\xad\xa6");

    sess.set_input("vhuohuohuo");
    auto vst = sess.state();
    assert(!vst.candidates.empty() && vst.candidates[0].word == "\xe7\x84\xb1");
    assert(sess.candidate_reading(0) == "y\xc3\xa0n");
    sess.reset();
    sess.close();

    double ja_load_ms = -1.0;
    if (!ja_dicts_dir.empty()) {
        const auto jt0 = std::chrono::steady_clock::now();
        eng.load_japanese(ja_dicts_dir);
        const auto jt1 = std::chrono::steady_clock::now();
        ja_load_ms = std::chrono::duration<double, std::milli>(jt1 - jt0).count();

        auto ja_sess = eng.new_japanese_session();

        // Standard Japanese conversion: nihongo -> 日本語
        ja_sess.set_input("nihongo");
        auto jp = ja_sess.ja_page(true);
        assert(jp.state.composing && !jp.state.candidates.empty());
        assert(jp.state.candidates[0].word == "\xe6\x97\xa5\xe6\x9c\xac\xe8\xaa\x9e");
        auto jsel = ja_sess.select_on_page(0);
        assert(jsel.handled && jsel.done && jsel.committed == "\xe6\x97\xa5\xe6\x9c\xac\xe8\xaa\x9e");

        // Open supplement modern term: gittohabu -> GitHub
        ja_sess.set_input("gittohabu");
        auto jp2 = ja_sess.ja_page(false);
        assert(!jp2.state.candidates.empty() && jp2.state.candidates[0].word == "GitHub");

        // F8 half-width katakana: gakkou -> ｶﾞｯｺｳ
        ja_sess.set_input("gakkou");
        auto f8 = ja_sess.process_key(0xffc5, false, false);
        assert(f8.handled && f8.done && f8.committed == "\xef\xbd\xb6\xef\xbe\x9e\xef\xbd\xaf\xef\xbd\xba\xef\xbd\xb3");

        ja_sess.close();
    }

    eng.close();

    // Verify isolated user.dict (and sibling ja_user.dict when JA was tested) flushed cleanly.
    {
        imecore::Engine eng2;
        assert(eng2.load_user_dict(user_dict) >= 1);
        eng2.close();
    }
    if (!ja_dicts_dir.empty()) {
        assert(std::filesystem::is_regular_file(tmp_user_dir / "ime" / "ja_user.dict"));
    }

    std::error_code ec;
    std::filesystem::remove_all(tmp_user_dir, ec);

    std::cout << "SDK verify PASSED (ABI v" << imecore::Engine::abi_version()
              << ", version=" << ver << ", entries=" << entries
              << ", zh_load=" << load_ms << " ms";
    if (ja_load_ms >= 0.0) {
        std::cout << ", ja_load=" << ja_load_ms << " ms";
    }
    std::cout << ")\n";
    return 0;
}
