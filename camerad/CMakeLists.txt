cmake_minimum_required(VERSION 3.20)
project(phone-camerad LANGUAGES C CXX)

set(CMAKE_CXX_STANDARD 23)
set(CMAKE_CXX_STANDARD_REQUIRED ON)
set(CMAKE_CXX_EXTENSIONS OFF)
set(CMAKE_C_STANDARD 11)
if(NOT CMAKE_BUILD_TYPE)
  set(CMAKE_BUILD_TYPE Release)
endif()
add_compile_options(-Wall -Wextra -Wno-missing-field-initializers)

# Everything but main.cpp and the glue to libcamera (libcamera.cpp) and to
# libgbinder (hal.cpp, gbinder.cpp): what test/camerad_test.cpp and
# test/hal_test.cpp test, on any host (camerad_test.go builds them without
# CMake too).
add_library(camerad STATIC src/aidl.cpp src/backend.cpp src/convert.cpp src/focus.cpp src/halcam.cpp src/lens.cpp src/metadata.cpp src/parcel.cpp src/proto.cpp src/provider.cpp src/surface.cpp)
target_include_directories(camerad PUBLIC src)
# AIDL's meta transactions are answered through the HAL host's own code
# (src/aidl.hpp): halhost/ is beside camerad/, in the tree and in the
# recipe's sources.
set(HALHOST_SRC ${CMAKE_CURRENT_SOURCE_DIR}/../halhost/src)
add_library(halaidl STATIC ${HALHOST_SRC}/aidl.c ${HALHOST_SRC}/parcel.c)
target_include_directories(halaidl PUBLIC ${HALHOST_SRC})
target_link_libraries(camerad PUBLIC halaidl)

# phone-camerad itself needs libcamera 0.8 or newer. AUTO builds it where
# libcamera is installed; ON makes its absence an error (the image's recipe).
set(CAMERAD_HELPER AUTO CACHE STRING "Build phone-camerad (AUTO, ON, OFF)")
# Its hal backend (a vendor's camera provider) needs libgbinder 1.1.48 or
# newer; AUTO adds it where libgbinder is installed, and with it
# phone-hal-fakecamera, the tests' provider as a service of the HAL host's
# binder (the emulator's image, yocto/kas/camerahal-qemu.yml).
set(CAMERAD_HAL AUTO CACHE STRING "Build phone-camerad's hal backend (AUTO, ON, OFF)")

find_package(Threads REQUIRED)
if(NOT CAMERAD_HELPER STREQUAL "OFF")
  find_package(PkgConfig)
  if(PkgConfig_FOUND)
    pkg_check_modules(LIBCAMERA IMPORTED_TARGET libcamera>=0.8)
    if(NOT CAMERAD_HAL STREQUAL "OFF")
      # gbinder.cpp runs GLib's main loop itself: libgbinder's .pc keeps
      # GLib private, and the linker takes no symbols through it.
      pkg_check_modules(GBINDER IMPORTED_TARGET libgbinder>=1.1.48 glib-2.0)
    endif()
  endif()
  if(LIBCAMERA_FOUND)
    add_executable(phone-camerad src/main.cpp src/libcamera.cpp)
    target_link_libraries(phone-camerad PRIVATE camerad PkgConfig::LIBCAMERA)
    if(GBINDER_FOUND)
      target_sources(phone-camerad PRIVATE src/hal.cpp src/gbinder.cpp)
      target_link_libraries(phone-camerad PRIVATE PkgConfig::GBINDER)
      target_compile_definitions(phone-camerad PRIVATE CAMERAD_HAL=1)
      add_executable(phone-hal-fakecamera test/fakehal.cpp test/fakeprovider.cpp src/gbinder.cpp)
      target_include_directories(phone-hal-fakecamera PRIVATE test)
      target_link_libraries(phone-hal-fakecamera PRIVATE camerad PkgConfig::GBINDER Threads::Threads)
      install(TARGETS phone-hal-fakecamera RUNTIME DESTINATION bin)
    elseif(CAMERAD_HAL STREQUAL "ON")
      message(FATAL_ERROR "CAMERAD_HAL=ON needs libgbinder 1.1.48 or newer")
    endif()
    install(TARGETS phone-camerad RUNTIME DESTINATION lib/phone/bin)
  elseif(CAMERAD_HELPER STREQUAL "ON")
    message(FATAL_ERROR "CAMERAD_HELPER=ON needs libcamera 0.8 or newer")
  endif()
endif()

enable_testing()
add_executable(camerad_test test/camerad_test.cpp)
target_link_libraries(camerad_test PRIVATE camerad)
add_test(NAME camerad_test COMMAND camerad_test)
add_executable(hal_test test/hal_test.cpp test/fakeprovider.cpp)
target_include_directories(hal_test PRIVATE test)
target_link_libraries(hal_test PRIVATE camerad Threads::Threads)
add_test(NAME hal_test COMMAND hal_test)
