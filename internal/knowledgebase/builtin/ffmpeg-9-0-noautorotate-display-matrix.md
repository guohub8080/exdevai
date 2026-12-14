---
id: ffmpeg-9-0-noautorotate-display-matrix
title: FFmpeg 9.0 在 -noautorotate 下重编码透传输入 Display Matrix 导致烤实旋转被二次旋转
tags: [ffmpeg, video, rotation, displaymatrix, ffmpeg9]
created: 2026-12-14
---

现象：升级 FFmpeg 8.x → 9.0 后，对带旋转元数据（Display Matrix）的视频传 -noautorotate 并用 transpose 滤镜物理烤实旋转重编码，产物虽已对调宽高，但 ffprobe 仍显示输出流与每一帧都带着原 rotation side_data，播放器打开会被二次旋转。

根因：FFmpeg 9.0 加强了 frame/stream side_data 传播语义：传入 -noautorotate 表示禁止自动旋转并保留输入侧数据，于是原 Display Matrix 被透传进编码器与输出容器（8.x 下重编码默认丢弃）。

避坑做法：若由业务层显式用 transpose 滤镜烤实旋转（视频流走重编码且无需写新旋转矩阵），在 -i 之前同时传入 -display_rotation 0 清除输入矩阵（或在滤镜链尾加 sidedata=mode=delete:type=DISPLAYMATRIX）；纯 remux (-c:v copy) 路径不要加，以保留原显示矩阵。
