// phone-camerad runs one camera for phone-mediad (camerad.go is mediad's
// side), through the backend --backend names (backend.hpp). With --list it
// prints the cameras, one JSON object a line, and ends. Otherwise it runs
// the camera --camera names (back, front, external or the backend's id)
// until its socket (fd 3) closes: it sends a hello line with the surface's
// memfd and puts frames into the surface upright and at most --fps a second.

#include <cstdio>
#include <memory>

#include <signal.h>

#include "backend.hpp"

int main(int argc, char** argv) {
    signal(SIGPIPE, SIG_IGN);
    const auto args = cam::parse_args(argc, argv);
    if (!args) {
        std::fprintf(stderr, "usage: phone-camerad --list | [--camera back|front|external|<id>] [--size WxH] [--fps N]"
                             " [--backend libcamera|hal [--hal-device PATH] [--hal-instance NAME]]\n");
        return 2;
    }
    std::unique_ptr<cam::Backend> backend;
    if (args->backend == "libcamera") {
        backend = cam::libcamera_backend();
    } else {
#if CAMERAD_HAL
        backend = cam::hal_backend(*args);
#else
        if (args->list)
            return 0;
        return cam::fail(cam::sock_fd, "phone-camerad was built without the hal backend");
#endif
    }
    return args->list ? backend->list(stdout) : backend->run(*args);
}
