cmake_minimum_required(VERSION 3.20)
project(phone-camerad LANGUAGES CXX)

set(CMAKE_CXX_STANDARD 23)
set(CMAKE_CXX_STANDARD_REQUIRED ON)
set(CMAKE_CXX_EXTENSIONS OFF)
if(NOT CMAKE_BUILD_TYPE)
  set(CMAKE_BUILD_TYPE Release)
endif()
add_compile_options(-Wall -Wextra -Wno-missing-field-initializers)

# Everything but the libcamera glue (main.cpp): what test/camerad_test.cpp
# tests, on any host (camerad_test.go builds it without CMake too).
add_library(camerad STATIC src/convert.cpp src/focus.cpp src/lens.cpp src/proto.cpp src/surface.cpp)
target_include_directories(camerad PUBLIC src)

# phone-camerad itself needs libcamera 0.8 or newer. AUTO builds it where
# libcamera is installed; ON makes its absence an error (the image's recipe).
set(CAMERAD_HELPER AUTO CACHE STRING "Build phone-camerad (AUTO, ON, OFF)")

if(NOT CAMERAD_HELPER STREQUAL "OFF")
  find_package(PkgConfig)
  if(PkgConfig_FOUND)
    pkg_check_modules(LIBCAMERA IMPORTED_TARGET libcamera>=0.8)
  endif()
  if(LIBCAMERA_FOUND)
    add_executable(phone-camerad src/main.cpp)
    target_link_libraries(phone-camerad PRIVATE camerad PkgConfig::LIBCAMERA)
    install(TARGETS phone-camerad RUNTIME DESTINATION lib/phone/bin)
  elseif(CAMERAD_HELPER STREQUAL "ON")
    message(FATAL_ERROR "CAMERAD_HELPER=ON needs libcamera 0.8 or newer")
  endif()
endif()

enable_testing()
add_executable(camerad_test test/camerad_test.cpp)
target_link_libraries(camerad_test PRIVATE camerad)
add_test(NAME camerad_test COMMAND camerad_test)
