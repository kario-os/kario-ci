cmake_minimum_required(VERSION 3.20)
project(phone-halhost LANGUAGES C)

set(CMAKE_C_STANDARD 11)
set(CMAKE_C_STANDARD_REQUIRED ON)
if(NOT CMAKE_BUILD_TYPE)
  set(CMAKE_BUILD_TYPE Release)
endif()
add_compile_options(-Wall -Wextra -Wno-missing-field-initializers)
include(GNUInstallDirs)

# The fake HAL service, the client library and its bridge, the radio relay
# and the fake radio are on libgbinder (BSD-3-Clause,
# recipes-support/libgbinder). AUTO builds them when it is there (the
# image); ON makes a missing libgbinder an error. The servicemanager and
# the tests need only the kernel's binder headers.
set(HAL_GBINDER AUTO CACHE STRING "Build the parts on libgbinder (AUTO, ON, OFF)")

find_package(Threads REQUIRED)

add_library(halcore STATIC src/parcel.c src/svcmgr.c src/json.c src/node.c
            src/aidl.c src/fmq.c src/sensors.c src/sensorhub.c src/sensorq.c
            src/radio.c src/relay.c src/fakeradio.c)
target_include_directories(halcore PUBLIC src)

add_executable(phone-hal-servicemanager src/servicemanager.c)
target_link_libraries(phone-hal-servicemanager PRIVATE halcore)
install(TARGETS phone-hal-servicemanager RUNTIME DESTINATION ${CMAKE_INSTALL_BINDIR})

if(NOT HAL_GBINDER STREQUAL "OFF")
  find_package(PkgConfig)
  if(PkgConfig_FOUND)
    pkg_check_modules(GBINDER IMPORTED_TARGET libgbinder glib-2.0)
  endif()
  if(GBINDER_FOUND)
    add_library(kariohal SHARED src/halclient.c)
    set_target_properties(kariohal PROPERTIES VERSION 0.1.0 SOVERSION 0)
    target_include_directories(kariohal PUBLIC include)
    target_link_libraries(kariohal PUBLIC PkgConfig::GBINDER)

    add_executable(phone-hal-fake src/fakehal.c)
    target_include_directories(phone-hal-fake PRIVATE src)
    target_link_libraries(phone-hal-fake PRIVATE PkgConfig::GBINDER)

    add_executable(phone-hal-bridge src/bridge.c)
    target_link_libraries(phone-hal-bridge PRIVATE kariohal halcore)

    # The vendor's sensors HAL to Kario's sensor protocol, and a fake
    # sensors HAL to try it on.
    add_executable(phone-hal-sensors src/sensorbridge.c)
    target_link_libraries(phone-hal-sensors PRIVATE kariohal halcore Threads::Threads)
    add_executable(phone-hal-fake-sensors src/fakesensors.c)
    target_link_libraries(phone-hal-fake-sensors PRIVATE halcore PkgConfig::GBINDER)

    add_executable(phone-hal-radio src/halradio.c)
    target_link_libraries(phone-hal-radio PRIVATE halcore PkgConfig::GBINDER)

    add_executable(phone-hal-fakeradio src/halfakeradio.c)
    target_link_libraries(phone-hal-fakeradio PRIVATE halcore PkgConfig::GBINDER)

    install(TARGETS kariohal phone-hal-fake phone-hal-bridge phone-hal-sensors phone-hal-fake-sensors
            phone-hal-radio phone-hal-fakeradio
            LIBRARY DESTINATION ${CMAKE_INSTALL_LIBDIR}
            RUNTIME DESTINATION ${CMAKE_INSTALL_BINDIR})
    install(FILES include/kario_hal.h DESTINATION ${CMAKE_INSTALL_INCLUDEDIR})
  elseif(HAL_GBINDER STREQUAL "ON")
    message(FATAL_ERROR "HAL_GBINDER=ON needs libgbinder and glib-2.0 (pkg-config)")
  endif()
endif()

# A call's route through the vendor's audio HAL: tested on a fake module,
# taken to the module by phone-hal-audio; the same fake module on binder
# for the emulator (phone-hal-fake-audio).
add_library(halaudio STATIC src/audiohal.c src/fakeaudio.c)
target_link_libraries(halaudio PUBLIC halcore)
if(GBINDER_FOUND)
  add_executable(phone-hal-audio src/audiobridge.c)
  target_link_libraries(phone-hal-audio PRIVATE kariohal halaudio)
  add_executable(phone-hal-fake-audio src/halfakeaudio.c)
  target_link_libraries(phone-hal-fake-audio PRIVATE halaudio PkgConfig::GBINDER)
  install(TARGETS phone-hal-audio phone-hal-fake-audio RUNTIME DESTINATION ${CMAKE_INSTALL_BINDIR})
endif()
add_executable(audiohal_test test/audiohal_test.c)
target_link_libraries(audiohal_test PRIVATE halaudio)
add_test(NAME audiohal_test COMMAND audiohal_test)

enable_testing()
add_executable(halhost_test test/halhost_test.c test/sensors_test.c)
target_link_libraries(halhost_test PRIVATE halcore Threads::Threads)
add_test(NAME halhost_test COMMAND halhost_test)

add_executable(radio_test test/radio_test.c)
target_link_libraries(radio_test PRIVATE halcore)
add_test(NAME radio_test COMMAND radio_test)
