ARG IMAGE_REGISTRY=docker.io/library
FROM ${IMAGE_REGISTRY}/maven:3.9.9-eclipse-temurin-21 AS build
WORKDIR /src
COPY pom.xml .
COPY src src
COPY web/mock-server/data web/mock-server/data
RUN mvn -B -ntp -DskipTests package
FROM ${IMAGE_REGISTRY}/eclipse-temurin:21-jre
WORKDIR /app
COPY --from=build /src/target/cartpilot-1.0.0.jar app.jar
ENV CARTPILOT_BIND=0.0.0.0
EXPOSE 18100
ENTRYPOINT ["java","-jar","app.jar"]
