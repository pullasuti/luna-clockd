# soundd: TFLite (from a tensorflow checkout, TENSORFLOW_SOURCE_DIR) plus
# soundd.cpp, linked static. Driven by build-soundd.sh.
cmake_minimum_required(VERSION 3.16)
project(soundd C CXX)

set(TENSORFLOW_SOURCE_DIR "" CACHE PATH "tensorflow checkout")
# v2.20.0's release_version.h wants the version from the build (bazel sets
# it, its CMake does not); flatbuffers' locale-independent parsing needs
# strtoll_l, which musl does not have (soundd parses no text).
add_compile_definitions(TF_MAJOR_VERSION=2 TF_MINOR_VERSION=20 TF_PATCH_VERSION=0
  TF_VERSION_SUFFIX= FLATBUFFERS_LOCALE_INDEPENDENT=0)
# TFLite's CMakeLists without XNNPACK (build-soundd.sh) needs two things it only
# has with it: an xnnpack-delegate target to set options on (an empty one, never
# built) and the FP16 headers for one of its kernels (fetched by its own module).
file(WRITE "${CMAKE_CURRENT_BINARY_DIR}/empty.cc" "")
add_library(xnnpack-delegate STATIC EXCLUDE_FROM_ALL "${CMAKE_CURRENT_BINARY_DIR}/empty.cc")
list(APPEND CMAKE_MODULE_PATH "${TENSORFLOW_SOURCE_DIR}/tensorflow/lite/tools/cmake/modules")
find_package(fp16_headers REQUIRED)
add_subdirectory("${TENSORFLOW_SOURCE_DIR}/tensorflow/lite"
  "${CMAKE_CURRENT_BINARY_DIR}/tensorflow-lite" EXCLUDE_FROM_ALL)

set(CMAKE_CXX_STANDARD 17)
add_executable(soundd soundd.cpp)
target_link_libraries(soundd tensorflow-lite)
if(CMAKE_CROSSCOMPILING)
  target_link_options(soundd PRIVATE -static -s)
endif()
