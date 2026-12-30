#include "imecore_wrapper.hpp"

#include <cassert>
#include <chrono>
#include <filesystem>
#include <iostream>
#include <string>

int main(int argc, char **argv) {
    if (argc < 2) {
        std::cerr << "usage: sdk_verify <dicts_dir>\n";
        return 2;
    }
    const std::string dicts_dir = argv[1];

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
    eng.close();

    // Verify isolated user.dict flushed cleanly upon Engine::close() (ime_engine_free).
    {
        imecore::Engine eng2;
        assert(eng2.load_user_dict(user_dict) >= 1);
        eng2.close();
    }

    std::error_code ec;
    std::filesystem::remove_all(tmp_user_dir, ec);

    std::cout << "SDK verify PASSED (ABI v" << imecore::Engine::abi_version()
              << ", version=" << ver << ", entries=" << entries
              << ", load=" << load_ms << " ms)\n";
    return 0;
}
