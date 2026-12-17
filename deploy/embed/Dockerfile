FROM python:3.11-slim
RUN pip install --no-cache-dir onnxruntime==1.22.1 tokenizers==0.21.4 numpy==2.2.6
WORKDIR /model
ADD --checksum=sha256:b60b6b43406a48bf3638526314f3d232d97058bc93472ff2de930d43686fa441 https://huggingface.co/Xenova/paraphrase-multilingual-MiniLM-L12-v2/resolve/main/tokenizer.json tokenizer.json
ADD --checksum=sha256:66fc00f5f29afcaff34092e1bdd20008ca3918265a82fb9695a551e510cc4ebc https://huggingface.co/Xenova/paraphrase-multilingual-MiniLM-L12-v2/resolve/main/onnx/model_quantized.onnx model_quantized.onnx
RUN chmod 444 tokenizer.json model_quantized.onnx
COPY server.py /server.py
ENV BIND=0.0.0.0
USER 65532
CMD ["python","/server.py"]
